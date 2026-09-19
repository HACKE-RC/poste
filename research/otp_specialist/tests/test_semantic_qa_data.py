from copy import deepcopy

import pytest

from otp_specialist.semantic_qa_data import align_answer, content_offsets, exact_answers, prepare_rows, summarize, tokenize_rows


def question(identifier, context, *, impossible=False):
    answer = {"text": context.split()[0], "answer_start": 0}
    return {"id": identifier, "question": "Which item?", "is_impossible": impossible,
            "answers": [] if impossible else [answer], "plausible_answers": [answer] if impossible else []}


def article(title, *paragraphs):
    return {"title": title, "paragraphs": [{"context": text, "qas": qs} for text, qs in paragraphs]}


def dataset(*articles):
    return {"version": "v2.0", "data": list(articles)}


def all_rows(splits):
    return splits["train"] + splits["dev"]


def test_unicode_offsets_and_alternative_dedup_preserve_occurrences():
    text = "é 🌟 BASIL and BASIL"
    first, second = text.index("BASIL"), text.rindex("BASIL")
    native = [{"text": "BASIL", "answer_start": i} for i in (first, first, second)]
    original = deepcopy(native)
    answers = exact_answers(text, native)
    assert native == original and len(answers) == 2
    assert [a["answer_start"] for a in answers] == [first, second]
    assert answers[0]["byte_start"] == 8
    for answer in answers:
        assert text.encode()[answer["byte_start"]:answer["byte_end"]].decode() == answer["text"]
    with pytest.raises(ValueError, match="source_mismatch"):
        exact_answers(text, native + [{"text": "basil", "answer_start": first}])
    with pytest.raises(ValueError, match="invalid_answer_fields"):
        exact_answers(text, [{"text": "é", "answer_start": False}])


def test_explicit_null_preserves_plausible_answers_without_promoting_them():
    text = "BASIL is only a plant."
    qa = question("negative", text, impossible=True)
    positive = question("positive", text)
    positive["question"] = "What is a plant?"
    source = dataset(article("Plants", (text, [qa, positive])))
    pristine = deepcopy(source)
    splits, rejected, summary = prepare_rows(source)
    rows = {r["source_qa_id"]: r for r in all_rows(splits)}
    assert source == pristine and not rejected
    assert rows["negative"]["null_target"] is True
    assert rows["negative"]["answers"] == [] and len(rows["negative"]["plausible_answers"]) == 1
    assert rows["negative"]["native_plausible_answers"] == qa["plausible_answers"]
    assert rows["positive"]["null_target"] is False
    assert all(not r["answer_annotation_complete"] and not r["unannotated_spans_are_negative"] for r in rows.values())
    assert summary["native_labels"] == {"impossible": 1, "answerable": 1}


def test_paragraph_bridges_and_title_components_form_before_quarantine():
    x, y, z = "First shared paragraph", "Second shared paragraph", "Distinct source"
    bad = question("bad", x)
    bad["answers"][0]["answer_start"] = 999
    source = dataset(article("A", (x, [question("a", x)])),
                     article("B", (x, [bad]), (y, [question("b", y)])),
                     article("C", (y, [question("c", y)])),
                     article(" A ", (z, [question("same-title", z)])),
                     article("D", ("Unique D", [question("d", "Unique D")])),
                     article("E", ("Unique E", [question("e", "Unique E")])))
    splits, rejected, summary = prepare_rows(source, dev_fraction=.4)
    rows = {r["source_qa_id"]: r for r in all_rows(splits)}
    assert len({rows[k]["group_id"] for k in ("a", "b", "c", "same-title")}) == 1
    assert len({rows[k]["split"] for k in ("a", "b", "c", "same-title")}) == 1
    assert len(rejected) == 1 and rejected[0]["source_qa_id"] == "bad"
    assert summary["groups_before_filtering"] == 3
    assert summary["native_rows"] == summary["semantic_valid_rows"] + summary["quarantined_rows"]
    assert prepare_rows(source, dev_fraction=.4) == (splits, rejected, summary)


def test_invalid_missing_and_contradictory_native_labels_are_quarantined():
    text = "A native source"
    positive = question("p", text)
    negative = question("n", text, impossible=True)
    missing = question("m", text); missing.pop("is_impossible")
    missing["question"] = "Missing label?"
    empty = question("e", text); empty["answers"] = []; empty["question"] = "Missing answer?"
    contradiction = question("c", text, impossible=True)
    contradiction["question"] = "Contradictory annotation?"; contradiction["answers"] = positive["answers"]
    splits, rejected, summary = prepare_rows(dataset(article("T", (text, [positive, negative, missing, empty, contradiction]))))
    assert not all_rows(splits) and len(rejected) == 5
    reasons = summary["quarantine_reasons"]
    assert reasons["contradictory_native_pair_labels"] == 2
    assert reasons["missing_or_invalid_native_label"] == 1
    assert reasons["answerable_missing_answers"] == 1
    assert reasons["impossible_has_positive_answers"] == 1


def test_duplicate_rows_preserved_but_conflicting_native_ids_rejected():
    text = "A source"
    q = question("same", text)
    splits, rejected, _ = prepare_rows(dataset(article("T", (text, [q, deepcopy(q)]))))
    assert len(all_rows(splits)) == 2 and not rejected
    assert len({r["id"] for r in all_rows(splits)}) == 2
    other = question("same", "Different source")
    splits, rejected, summary = prepare_rows(dataset(article("T", (text, [q]), ("Different source", [other]))))
    assert not all_rows(splits) and len(rejected) == 2
    assert summary["quarantine_reasons"]["conflicting_native_id"] == 2


def test_invalid_plausible_offset_is_not_silently_ignored():
    text = "A source"
    q = question("q", text, impossible=True)
    q["plausible_answers"][0]["text"] = "wrong"
    splits, rejected, _ = prepare_rows(dataset(article("T", (text, [q]))))
    assert not all_rows(splits) and len(rejected) == 1
    assert "plausible_answers:answer_source_mismatch" in rejected[0]["reasons"]


def test_full_token_lengths_exclude_without_truncation_and_keep_text():
    source = dataset(article("Short", ("Small source", [question("short", "Small source")])),
                     article("Long", ("Long source" * 20, [question("long", "Long source" * 20)])))
    splits, _, _ = prepare_rows(source)
    original = {r["id"]: (r["context"], r["question"]) for r in all_rows(splits)}
    calls = []
    def tokenizer(texts, **kwargs):
        calls.append(kwargs)
        return {"input_ids": [list(range(len(text) + 2)) for text in texts],
                "offset_mapping": [[(0, 0)] + [(i, i+1) for i in range(len(text))] + [(0, 0)] for text in texts],
                "special_tokens_mask": [[1] + [0] * len(text) + [1] for text in texts]}
    for rows in splits.values():
        tokenize_rows(rows, tokenizer, source_cap=30, query_cap=20, batch_size=1)
    counts = summarize(splits)
    assert sum(r["loss_eligible"] for r in all_rows(splits)) == 1
    assert sum(v["overlength_rows"] for v in counts.values()) == 1
    assert all(not c["truncation"] and c["padding"] is False and c["add_special_tokens"] for c in calls)
    assert all(original[r["id"]] == (r["context"], r["question"]) for r in all_rows(splits))


def test_alignment_rejects_subtoken_rounding_and_keeps_unicode_piece_group():
    answer = exact_answers("BASIL", [{"text": "ASI", "answer_start": 1}])[0]
    result = align_answer(answer, [(0, 0), (0, 5), (0, 0)])
    assert not result["token_boundary_exact"] and result["token_start"] is None
    assert result["answer_start"] == 1 and result["answer_end"] == 4
    glyph = exact_answers("🌟x", [{"text": "🌟", "answer_start": 0}])[0]
    result = align_answer(glyph, [(0, 0), (0, 1), (0, 1), (1, 2), (0, 0)])
    assert result["token_boundary_exact"] and (result["token_start"], result["token_end_exclusive"]) == (1, 3)
    assert not align_answer(answer, []) ["token_boundary_exact"]


def test_unaligned_positive_excludes_whole_row_but_plausible_does_not_gate_null():
    text = "BASIL"
    positive = question("p", text)
    positive["answers"] += [{"text": "ASI", "answer_start": 1}]
    negative = question("n", text, impossible=True)
    negative["question"] = "A different question?"
    negative["plausible_answers"] = [{"text": "ASI", "answer_start": 1}]
    splits, rejected, _ = prepare_rows(dataset(article("T", (text, [positive, negative]))))
    def tokenizer(texts, **kwargs):
        return {"input_ids": [[1, 2, 3] for _ in texts],
                "offset_mapping": [[(0, 0), (0, len(t)), (0, 0)] for t in texts],
                "special_tokens_mask": [[1, 0, 1] for _ in texts]}
    for rows in splits.values():
        tokenize_rows(rows, tokenizer)
    rows = {r["source_qa_id"]: r for r in all_rows(splits)}
    assert not rejected and not rows["p"]["loss_eligible"] and rows["n"]["loss_eligible"]
    assert len(rows["p"]["answers"]) == 2 and len(rows["p"]["native_answers"]) == 2
    assert rows["n"]["null_target"] and not rows["n"]["plausible_answers"][0]["token_boundary_exact"]
    totals = summarize(splits)
    assert sum(x["alignment_excluded_rows"] for x in totals.values()) == 1
    assert sum(x["overlength_rows"] for x in totals.values()) == 0


def test_tokenizer_bad_offsets_fail_without_admission():
    splits, _, _ = prepare_rows(dataset(article("T", ("X", [question("p", "X")]))))
    def tokenizer(texts, **kwargs):
        return {"input_ids": [[1] for _ in texts], "offset_mapping": [[(0, 999)] for _ in texts],
                "special_tokens_mask": [[0] for _ in texts]}
    with pytest.raises(ValueError, match="outside original source"):
        tokenize_rows(all_rows(splits), tokenizer)


def test_content_mapping_is_source_only_unicode_whitespace_not_answer_rounding():
    text = "\u2003Houston, Texas \nBASIL"
    raw = [(0, 0), (0, 8), (8, 9), (9, 15), (15, 17), (17, 22), (0, 0)]
    pristine = deepcopy(raw)
    offsets = content_offsets(text, raw)
    assert raw == pristine and offsets == [[0, 0], [1, 8], [8, 9], [10, 15], [17, 17], [17, 22], [0, 0]]
    native = exact_answers(text, [{"text": "Houston, Texas", "answer_start": 1}])[0]
    assert not align_answer(native, raw)["token_boundary_exact"]
    fixed = align_answer(native, offsets)
    assert fixed["token_boundary_exact"] and (fixed["token_start"], fixed["token_end_exclusive"]) == (1, 4)
    interior = exact_answers(text, [{"text": "Texas \nBASIL", "answer_start": 10}])[0]
    assert align_answer(interior, offsets)["token_boundary_exact"]
    partial = exact_answers(text, [{"text": "ASI", "answer_start": 18}])[0]
    assert not align_answer(partial, offsets)["token_boundary_exact"]
    leading = exact_answers(text, [{"text": "\u2003Houston", "answer_start": 0}])[0]
    assert not align_answer(leading, offsets)["token_boundary_exact"]


def test_bytelevel_whitespace_rescue_keeps_raw_offsets_and_native_answers():
    q = question("p", " BASIL")
    q["answers"][0]["answer_start"] = 1
    splits, _, _ = prepare_rows(dataset(article("T", (" BASIL", [q]))))
    def tokenizer(texts, **kwargs):
        return {"input_ids": [[1, 9, 2] for _ in texts],
                "offset_mapping": [[(0, 0), (0, len(t)), (0, 0)] for t in texts],
                "special_tokens_mask": [[1, 0, 1] for _ in texts]}
    tokenize_rows(all_rows(splits), tokenizer)
    row = all_rows(splits)[0]
    assert row["loss_eligible"] and row["native_answers"] == q["answers"]
    assert row["source_token_offsets"] == [[0, 0], [0, 6], [0, 0]]
    assert row["source_content_offsets"] == [[0, 0], [1, 6], [0, 0]]
    assert row["source_endpoint_mask"] == [False, True, False]
    assert row["answers"][0]["whitespace_trim_only_rescue"]
    assert not row["answers"][0]["canonical_differs_from_first_cover"]


def test_summary_detects_cross_split_source_component_leakage():
    text = "A source"
    splits, _, _ = prepare_rows(dataset(article("T", (text, [question("q", text)]))))
    row = all_rows(splits)[0]
    row.update(loss_eligible=True, exclusion_reasons=[], source_tokens=5, query_tokens=5)
    row["answers"][0].update(native_answer_edge_whitespace=False, token_boundary_exact=True)
    with pytest.raises(ValueError, match="Cross-split"):
        summarize({"train": [row], "dev": [deepcopy(row)]})

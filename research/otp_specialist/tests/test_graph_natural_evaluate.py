"""Pure adapter/registration checks; no neural model construction or forward."""
from copy import deepcopy
import json
from types import SimpleNamespace

import pytest
import torch

from otp_specialist.graph_natural_evaluate import (
    MAX_TOKENS, READOUTS, checked_source_batch, prediction_record, read_rows,
    select_readout, sha256, source_files, summarize, validate_provenance, verify_files,
)


def row(text="é123 / é123", *, empty=False):
    spans = [] if empty else [dict(start=0, end=4, text="é123", purpose="auth", status="current", eligible=True),
                             dict(start=7, end=11, text="é123", purpose="auth", status="old", eligible=False)]
    return {"id": "one", "text": text, "spans": spans}


def decoded(source):
    return {"proposals": [{k: s[k] for k in ("start", "end", "text", "purpose", "status")}
                          | {"score": float(s["eligible"])} for s in source["spans"]], "error": None}


def test_registry_never_guesses_an_initial_or_conflicting_readout():
    for name in READOUTS:
        assert select_readout({"readout": name}) == name
        assert select_readout({}, name) == name
    with pytest.raises(ValueError, match="registered override"):
        select_readout({"arm": "initial_composed"})
    with pytest.raises(ValueError, match="contradicts"):
        select_readout({"readout": "direct"}, "widest_path_max_min")
    with pytest.raises(ValueError):
        select_readout({"readout": "mystery"})


def test_exact_unicode_and_repeated_occurrences_remain_distinct():
    source = row()
    record = prediction_record(source, decoded(source))
    assert not record["error"]
    assert len(record["spans"]) == len(record["proposals"]) == 2
    result = summarize([source], [record])
    assert result["actions"]["summary"]["correct_actions"] == 1
    assert result["annotated_occurrences"]["joint_correct"] == 2
    assert source == row()  # No normalization or mutation.


def test_source_mismatch_low_score_and_nonfinite_all_fail_closed():
    source = row()
    for change in ({"start": 1}, {"text": "different", "score": 0}, {"score": float("nan")}, {"status": "invented"}):
        value = decoded(source)
        value["proposals"][0].update(change)
        record = prediction_record(source, value)
        assert record["error"]
        result = summarize([source], [record])
        assert result["actions"]["summary"]["failure_messages"] == 1
        assert result["annotated_occurrences"]["unscored_occurrences"] == 2
        json.dumps(record, allow_nan=False)


def test_failed_no_code_is_not_correct_abstain_and_missing_stays_attempted():
    source = row("Plain source", empty=True)
    error = prediction_record(source, {"proposals": [], "error": "work guard"})
    for records in ([error], []):
        result = summarize([source], records)["actions"]["summary"]
        assert result["messages"] == 1
        assert result["correct_actions"] == 0
        assert result["failure_messages"] == 1


def test_partial_annotations_do_not_fabricate_negative_candidate_labels():
    source = row()
    value = decoded(source)
    value["proposals"].append({"start": 5, "end": 6, "text": "/", "purpose": "reference",
                               "status": "current", "score": 0})
    result = summarize([source], [prediction_record(source, value)])
    assert result["annotated_occurrences"]["annotated_occurrences"] == 2
    assert result["annotated_occurrences"]["joint_correct"] == 2
    assert "precision" not in result["annotated_occurrences"]
    assert result["actions"]["summary"]["correct_actions"] == 1


class TokenizerStub:
    """Uses real tokenizer metadata fields; deliberately no annotations."""
    def __init__(self, lengths, *, rewrite=False, missing_byte=False):
        self.lengths, self.rewrite, self.missing_byte = lengths, rewrite, missing_byte
        self.seen = None

    def encode_batch(self, texts):
        self.seen = texts
        width = max(self.lengths)
        return {"attention_mask": torch.tensor([[1] * n + [0] * (width-n) for n in self.lengths]),
                "metadata": [SimpleNamespace(text=t + ("!" if self.rewrite else ""), utf8_bytes=t.encode()) for t in texts],
                "byte_mask": torch.tensor([[1] * (len(t.encode()) - int(self.missing_byte)) for t in texts])}


def test_full_source_gate_accepts_over1024_rejects_over2048_and_byte_loss():
    tokenizer = TokenizerStub([1066])
    batch, sizes = checked_source_batch(tokenizer, ["é全文\nexact"], [1066])
    assert sizes == [1066] and tokenizer.seen == ["é全文\nexact"]
    assert not any(k in batch for k in ("spans", "targets", "aliases", "graph"))
    for stub in (TokenizerStub([MAX_TOKENS+1]), TokenizerStub([2], rewrite=True), TokenizerStub([2], missing_byte=True)):
        with pytest.raises(ValueError):
            checked_source_batch(stub, ["é"])
    with pytest.raises(ValueError, match="lengths changed"):
        checked_source_batch(TokenizerStub([3]), ["é"], [4])


def provenance(tmp_path, *, capacity=False):
    run = tmp_path / "run"
    (run / "sources").mkdir(parents=True)
    (run / "tokenizer").mkdir()
    (run / "sources" / "model.py").write_text("# historical source\n")
    (run / "tokenizer" / "tokenizer.json").write_text("{}")
    final = run / ("final.pt" if capacity else "composed_bottleneck/final.pt")
    final.parent.mkdir(exist_ok=True)
    final.write_bytes(b"fixture checkpoint, not loaded")
    config = {"protocol_sha256": "a"*64, "source_sha256": {"model.py": sha256(run / "sources/model.py")},
              "tokenizer_files": {"tokenizer/tokenizer.json": sha256(run / "tokenizer/tokenizer.json")}}
    (run / "config.json").write_text(json.dumps(config))
    complete = {"complete": True, "config_sha256": sha256(run / "config.json")}
    if capacity:
        complete["training"] = {"final_sha256": sha256(final)}
    else:
        complete["files_sha256"] = {str(final.relative_to(run)): sha256(final), **config["tokenizer_files"]}
    (run / "completion.json").write_text(json.dumps(complete))
    return run, final, {"model_kind": "joint_graph_v1", "protocol_sha256": "a"*64}


@pytest.mark.parametrize("capacity", [False, True])
def test_provenance_binds_checkpoint_completed_run_tokenizer_and_archived_source(tmp_path, capacity):
    run, final, saved = provenance(tmp_path, capacity=capacity)
    files, _ = validate_provenance(run, final, run / "tokenizer", saved)
    assert len(files) == 5
    (run / "sources/model.py").write_text("changed")
    with pytest.raises(ValueError, match="Frozen files changed"):
        validate_provenance(run, final, run / "tokenizer", saved)


def test_unbound_tokenizer_and_checkpoint_and_missing_tokenizer_rejected(tmp_path):
    run, final, saved = provenance(tmp_path)
    extra = run / "tokenizer/extra.json"
    extra.write_text("{}")
    with pytest.raises(ValueError, match="inventory"):
        validate_provenance(run, final, run / "tokenizer", saved)
    extra.unlink()
    final.write_bytes(b"changed")
    with pytest.raises(ValueError, match="Checkpoint"):
        validate_provenance(run, final, run / "tokenizer", saved)
    (run / "tokenizer/tokenizer.json").unlink()
    with pytest.raises(ValueError):
        verify_files({str(run / "tokenizer/tokenizer.json"): "x"})


def test_imported_source_closure_covers_encoder_alignment_and_both_decoders():
    names = {__import__("pathlib").Path(p).name for p in source_files()}
    assert {"pretrained.py", "source_alignment.py", "tokenization.py", "model.py", "block_context.py",
            "composed_binding.py", "composed_binding_decode.py", "joint_graph_decode.py", "evaluation.py"} <= names


def test_gold_input_validation_has_no_model_dependency(tmp_path):
    path = tmp_path / "data.jsonl"
    path.write_text(json.dumps(row()) + "\n")
    assert read_rows(path) == [row()]
    value = deepcopy(row())
    value["spans"][0]["text"] = "mismatch"
    path.write_text(json.dumps(value))
    with pytest.raises(ValueError, match="source_text_mismatch"):
        read_rows(path)

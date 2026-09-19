"""Offline V10 contract checks: random models and synthetic source only."""
import copy
import json
from pathlib import Path
from types import SimpleNamespace

import pytest
import torch

from otp_specialist import encoder_adaptation_train as base
from otp_specialist import joint_context_data as data
from otp_specialist import joint_context_train as train
from otp_specialist.encoder_expansion_data import PROJECT
from otp_specialist.encoder_retention import digest_json
from otp_specialist.status_weight_loss import rng_state, same_tensors
from otp_specialist.tokenization import SourceMetadata
from test_encoder_adaptation_train import setup


def batches(setup, empty_extra=False):
    model, tokenizer, templates = setup
    core = []
    for i in range(16):
        row = copy.deepcopy(templates[i % len(templates)])
        row["id"] = f"core-{i}"
        core.append(row)
    extra = [copy.deepcopy(templates[1] if empty_extra else core[i]) for i in range(4)]
    for i, row in enumerate(extra):
        row["id"] = core[i]["id"] if not empty_extra else f"extra-empty-{i}"
    base.configure_trainable(model)
    base.training_mode(model)
    anchor = {r["id"]: torch.randn(len(r["spans"]), 7) for r in core[:12]}
    hashes = {r["id"]: digest_json(r) for r in core[:12]}
    return model, core, base.full_batch(tokenizer, core, "cpu"), extra, data.full_source_batch(tokenizer, extra, "cpu"), anchor, hashes


@pytest.mark.parametrize("empty_extra", [False, True])
def test_two_forward_loss_gradients_rng_and_core_only_retention(setup, empty_extra):
    model, core, cb, extra, eb, anchor, hashes = batches(setup, empty_extra)
    reference = copy.deepcopy(model)
    encoded = []
    hook = model.backbone.register_forward_hook(lambda _, args, output: encoded.append(len(args[0]) if args else 1))
    torch.manual_seed(17)
    try:
        actual, detail = train.step_loss(model, cb, core, eb, extra, anchor, hashes)
        actual.backward()
        after = rng_state()
    finally:
        hook.remove()
    torch.manual_seed(17)
    a, outputs, features = base.forward_document_state(reference, cb, core)
    b, _, _ = base.forward_document_state(reference, eb, extra)
    kl = train.purpose_kl(outputs[:12], [anchor[r["id"]] for r in core[:12]], a.new_zeros(()))
    boundary = train.boundary_ce(features.boundary_logits[:12], cb["metadata"][:12], core[:12])
    expected = a + .25 * b
    expected = expected + kl
    expected = expected + boundary
    expected.backward()
    assert len(encoded) == 2 and torch.equal(actual, expected)
    assert same_tensors(after, rng_state())
    for (name, p), (_, q) in zip(model.named_parameters(), reference.named_parameters(), strict=True):
        assert same_tensors([p.grad], [q.grad]), name
    assert detail["source_ids"] == [r["id"] for r in core]
    assert detail["extra_source_ids"] == [r["id"] for r in extra]
    assert detail["tokens"]["core"]["documents"] == 16
    assert detail["tokens"]["extra"]["documents"] == 4
    if empty_extra:
        assert detail["components"]["extra_task"] == 0
        assert detail["target_counts"]["extra"]["empty_documents"] == 4
    else:
        assert set(detail["source_ids"]) & set(detail["extra_source_ids"])


def test_actual_first_core_reference_saves_tensors_and_preserves_rng(setup, tmp_path):
    model, core, cb, extra, eb, anchor, hashes = batches(setup)
    torch.manual_seed(53)
    before = rng_state()
    calls = []
    hook = model.backbone.register_forward_hook(lambda *args: calls.append(1))
    reference = train.first_core_reference(model, cb, core)
    assert len(calls) == 1  # This is a discarded forward, not zero-call observation.
    assert same_tensors(before, rng_state())
    assert all(p.grad is None for p in model.parameters())
    torch.manual_seed(17)
    _, detail = train.step_loss(model, cb, core, eb, extra, anchor, hashes, reference, tmp_path / "proof.pt")
    hook.remove()
    assert len(calls) == 3
    proof = torch.load(tmp_path / "proof.pt", weights_only=True)
    assert proof["source_ids"] == [r["id"] for r in core]
    assert all(torch.equal(value, proof["observed"][key]) for key, value in proof["reference"].items())
    assert detail["first_core_parity"]["loss_logits_rng_exact"]
    reference["loss"] = reference["loss"] + 1
    torch.manual_seed(17)
    with pytest.raises(ValueError, match="first core"):
        train.step_loss(model, cb, core, eb, extra, anchor, hashes, reference)


def test_extra_denominator_and_auxiliary_admission_fail_before_forward(setup):
    model, core, cb, extra, eb, anchor, hashes = batches(setup)
    with pytest.raises(ValueError, match="four documents"):
        train.step_loss(model, cb, core, eb, extra[:3], anchor, hashes)
    core[15] = core[0]
    with pytest.raises(ValueError, match="Retention row"):
        train.step_loss(model, cb, core, eb, extra, anchor, hashes)


class LiteralTokenizer:
    """Tokenizer mock uses REAL SourceMetadata, which has no input_ids member."""
    def encode(self, text):
        return SimpleNamespace(input_ids=tuple(range(len(text) + 2)))

    def encode_batch(self, texts, device=None):
        sizes = [len(self.encode(t).input_ids) for t in texts]
        sources = [SourceMetadata.from_text(t) for t in texts]
        ids = torch.zeros((len(texts), max(sizes)), dtype=torch.long)
        mask = torch.zeros_like(ids, dtype=torch.bool)
        byte_mask = torch.zeros((len(texts), max(1, max(len(s.utf8_bytes) for s in sources))), dtype=torch.bool)
        for i, (n, source) in enumerate(zip(sizes, sources, strict=True)):
            mask[i, :n] = True
            byte_mask[i, :len(source.utf8_bytes)] = True
        return {"input_ids": ids, "attention_mask": mask, "byte_mask": byte_mask, "metadata": sources}


def test_real_source_metadata_long_unicode_and_inherited512_gate():
    text = "A" * 520 + "a\u0301\u0323"
    row = {"id": "unicode", "text": text, "spans": [{"start": 520, "end": 523, "text": text[520:]}]}
    tokenizer = LiteralTokenizer()
    assert not hasattr(SourceMetadata.from_text(text), "input_ids")
    batch = data.full_source_batch(tokenizer, [row], "cpu")
    assert data.batch_tokens(batch)["max_tokens"] == 525
    assert int(batch["byte_mask"].sum()) == len(text.encode())
    with pytest.raises(ValueError, match="exceeds512"):
        base.full_batch(tokenizer, [row], "cpu")
    with pytest.raises(ValueError, match="exceeds1024"):
        data.full_source_batch(tokenizer, [{"text": "A" * 1023, "spans": []}], "cpu")
    row["spans"][0]["text"] = "a"
    with pytest.raises(ValueError, match="exact Unicode"):
        data.full_source_batch(tokenizer, [row], "cpu")


@pytest.mark.parametrize("mutation", ["source", "token_truncation", "byte_truncation"])
def test_silent_source_truncation_rejected(mutation):
    class Broken(LiteralTokenizer):
        def encode_batch(self, texts, device=None):
            batch = super().encode_batch(texts, device)
            if mutation == "source": batch["metadata"][0] = SourceMetadata.from_text("different")
            elif mutation == "token_truncation": batch["attention_mask"][0, -1] = False
            else: batch["byte_mask"][0, -1] = False
            return batch
    with pytest.raises(ValueError, match="Tokenizer source"):
        data.full_source_batch(Broken(), [{"text": "ab\u0301", "spans": []}], "cpu")


def evidence_fixture():
    span = {"start": 0, "end": 2, "text": "A7", "purpose": "auth", "status": "old", "eligible": False}
    row = {"id": "synthetic:base", "scene_id": "synthetic", "family": "train_example", "split": "train",
        "variant": "base", "subject": "", "body": "A7 was revoked.", "html": "", "text": "A7 was revoked.",
        "spans": [span], "tags": []}
    side = {"id": row["id"], "pair_id": row["scene_id"], "intervention": "base", "candidate_annotations_complete": True,
        "candidate_keys": ["primary"], "evidence": [{k: span[k] for k in ("start", "end", "text")} | {
            "support": [], "contradiction": [{"start": 0, "end": len(row["text"]), "text": row["text"]}], "uncertainty": []}]}
    return row, side


@pytest.mark.parametrize("mutation", [None, "incomplete", "wrong_id", "offset", "key", "wrong_split"])
def test_evidence_join_preserves_complete_exact_training_source(mutation):
    row, side = evidence_fixture()
    if mutation == "incomplete": side["candidate_annotations_complete"] = False
    elif mutation == "wrong_id": side["id"] = "other"
    elif mutation == "offset": side["evidence"][0]["end"] = 1
    elif mutation == "key": side["candidate_keys"] = []
    elif mutation == "wrong_split": row["split"] = "dev"
    if mutation is None:
        assert data.join_evidence([row], [side]) == [row]
    else:
        with pytest.raises(ValueError): data.join_evidence([row], [side])


def test_extra_schedule_once_and_duplicate_cross_group_exposure_is_valid():
    cohorts = {"common_replay": list(range(4000)), "expanded_teacher": list(range(152)), "evidence_train": list(range(4000))}
    orders, hashes = data.schedules(cohorts, 1000)
    assert sorted(i for step in orders["extra"] for i in step) == list(range(4000))
    assert hashes["extra"] == "df9cec25a501f2b728181bc70a29c52f4c68578280e47ff4163b8808074d18af"
    duplicate_step = next(i for i in range(1000) if set(orders["common_replay"][i]) & set(orders["extra"][i]))
    core, extra = data.scheduled_rows(cohorts, orders, "extra_common", duplicate_step)
    assert len(core) == 16 and len(extra) == 4 and set(core[:12]) & set(extra)


def test_shared_budget_and_full_prerequisite(tmp_path):
    clock = [0.]
    budget = train.Budget(tmp_path / "budget.json", False, lambda: clock[0])
    budget.begin("extra_common", "common_replay"); clock[0] = 300.; budget.finish()
    budget.begin("extra_evidence", "evidence_train"); clock[0] = 600.
    with pytest.raises(TimeoutError): budget.check()
    with pytest.raises(ValueError, match="before loading"):
        data.prepare(SimpleNamespace(steps=1000, preflight_only=False, canary=None))


def test_protocol_and_transitive_source_snapshot(tmp_path):
    protocol = json.loads((PROJECT / "experiments/joint_context_v10.json").read_text())
    data.validate_protocol(protocol)
    protocol["training"]["extra_batch_documents"] = 5
    with pytest.raises(ValueError): data.validate_protocol(protocol)
    closure = train.sources()
    assert {"joint_context_train.py", "joint_context_data.py", "source_alignment.py", "encoder_retention.py"} <= set(closure)
    bound = {}
    saved = train.snapshot_sources(tmp_path, {"joint_context_data.py": closure["joint_context_data.py"]}, bound)
    train.verify_files(bound)
    Path(saved["joint_context_data.py"]["path"]).write_text("altered")
    with pytest.raises(ValueError): train.verify_files(bound)


def saved_cell(setup, tmp_path):
    """Synthetic saved tensors exercise validation without a training campaign."""
    model = setup[0]
    parent = {name: value.clone() for name, value in model.state_dict().items()}
    selected = base.selected_state(parent)
    updated = {name: value + .01 if name in selected else value.clone() for name, value in parent.items()}
    cell = "extra_common"
    directory = tmp_path / cell
    directory.mkdir()
    ids = {name: [f"{name}-{i}" for i in range(count)] for name, count in
           (("common_replay", 4000), ("expanded_teacher", 152), ("evidence_train", 4000))}
    orders, hashes = data.schedules(ids, 4)
    config = {"steps": 4, "execution_only_canary": True, "protocol_sha256": data.PROTOCOL_SHA,
        "anchor": {"cache_sha256": "cache", "checkpoint_sha256": "checkpoint"}, "orders": hashes,
        "cohorts": {name: {"ids": values, "token_lengths": [3] * len(values)} for name, values in ids.items()}}
    train.write_json(tmp_path / "config.json", config)
    meta = train.cell_metadata(cell, config, train.sha256(tmp_path / "config.json"))
    torch.save(selected, directory / "initial_trainable.pt")
    initialization = {"initial_trainable_sha256": train.tensor_hash(selected),
                      "initial_tensor_file_sha256": train.sha256(directory / "initial_trainable.pt")}
    train.write_json(directory / "initialization.json", initialization)
    snapshot = {"loss": torch.tensor(2.), "rng0": torch.tensor([7], dtype=torch.uint8)}
    parity = {"reference": snapshot, "observed": copy.deepcopy(snapshot),
              "source_ids": data.scheduled_rows(ids, orders, cell, 0)[0]}
    torch.save(parity, directory / "first_core_parity.pt")
    lines = []
    for step in range(4):
        core, extra = data.scheduled_rows(ids, orders, cell, step)
        line = {"step": step + 1, "loss": 3.75, "source_ids": core, "extra_source_ids": extra,
            "components": {"core_task": 2., "extra_task": 4., "weighted_extra": 1.,
                           "purpose_kl": .5, "boundary_ce": .25, "weighted_total": 3.75},
            "gradient_norms": {"block5": 1., "block6": 1., "head": 1.},
            "tokens": {name: {"documents": n, "nonpadding_tokens": n * 3, "padded_tokens": n * 3,
                              "max_tokens": 3, "per_document_tokens": [3] * n} for name, n in (("core", 16), ("extra", 4))}}
        if step == 0:
            line["first_core_parity"] = {"loss_logits_rng_exact": True, "reference_noop": True,
                "reference_sha256": train.tensor_hash(snapshot), "observed_sha256": train.tensor_hash(snapshot)}
        lines.append(line)
    (directory / "steps.jsonl").write_text("".join(json.dumps(line) + "\n" for line in lines))
    state = {"model_state": updated, "joint_context": meta,
        "encoder_adaptation": {"parent_sha256": train.PARENT_SHA, "arm": cell,
            "config_sha256": meta["config_sha256"], "steps": 4, "execution_only_canary": True}}
    torch.save(state, directory / "best.pt")
    record = {"steps": 4, "joint_context": meta, "initial_trainable_sha256": train.tensor_hash(selected),
        "final_trainable_sha256": train.tensor_hash(base.selected_state(updated)), "changed_trainable_tensors": 18,
        "frozen_tensors_unchanged": 49, "order_sha256": hashes, "training_loss": [3.75] * 4}
    train.write_json(directory / "training.json", record)
    return directory, parent, config, record, lines


@pytest.mark.parametrize("mutation", [None, "extra_id", "missing_step", "padding", "parity", "frozen", "component"])
def test_saved_artifact_semantics_checked_after_hash_rebinding(setup, tmp_path, mutation):
    directory, parent, config, record, lines = saved_cell(setup, tmp_path)
    if mutation == "extra_id": lines[0]["extra_source_ids"][0] = "unplanned"
    elif mutation == "missing_step": lines.pop()
    elif mutation == "padding": lines[0]["tokens"]["extra"]["padded_tokens"] += 1
    elif mutation == "component": lines[0]["components"].pop("extra_task")
    elif mutation == "parity":
        proof = torch.load(directory / "first_core_parity.pt", weights_only=True)
        proof["observed"]["loss"] += 1
        torch.save(proof, directory / "first_core_parity.pt")
    elif mutation == "frozen":
        state = torch.load(directory / "best.pt", weights_only=True)
        state["model_state"]["boundaries.bias"][0] += 1
        torch.save(state, directory / "best.pt")
    (directory / "steps.jsonl").write_text("".join(json.dumps(line) + "\n" for line in lines))
    info = {**record, **{field: train.sha256(directory / filename) for filename, field in train.ARTIFACT_KEYS.items()}}
    if mutation is None:
        train.validate_cell(directory, "extra_common", config, parent, info)
    else:
        with pytest.raises(ValueError): train.validate_cell(directory, "extra_common", config, parent, info)

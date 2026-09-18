from copy import deepcopy
from types import SimpleNamespace

import pytest
import torch
from torch import nn
from transformers import ModernBertConfig

from otp_specialist.experiment import sha256, write_rows
from otp_specialist.lowrank_embedding import replace_ettin_embedding
from otp_specialist.lowrank_train import (
    factor_checkpoint, install_saved_factors, load_recovered_checkpoint,
    load_recovery_rows, plan_training_windows, recovery_loss, run,
)
from otp_specialist.pretrained import EttinConfig, EttinOTPModel
from otp_specialist.tokenization import ByteBPETokenizer


def tiny_model(vocab_size=32):
    torch.set_num_threads(1)
    config = ModernBertConfig(vocab_size=vocab_size, hidden_size=16, intermediate_size=24,
                             num_hidden_layers=2, num_attention_heads=2,
                             global_attn_every_n_layers=2, local_attention=8,
                             max_position_embeddings=64, pad_token_id=0,
                             cls_token_id=1, sep_token_id=2)
    return EttinOTPModel(EttinConfig(byte_width=8, dropout=0, hf_config=config.to_dict()),
                        load_pretrained=False).eval().requires_grad_(False)


def test_loss_ignores_padding_empty_bytes_and_teacher_gradients():
    torch.manual_seed(17)
    teacher = SimpleNamespace(projected_semantic=torch.randn(2, 3, 4, requires_grad=True),
                              boundary_logits=torch.randn(2, 5, 5, requires_grad=True))
    student = SimpleNamespace(projected_semantic=torch.randn(2, 3, 4, requires_grad=True),
                              boundary_logits=torch.randn(2, 5, 5, requires_grad=True))
    masks = {"attention_mask": torch.tensor([[1, 1, 0], [1, 0, 0]]).bool(),
             "byte_mask": torch.tensor([[1, 1, 1, 0, 0], [0, 0, 0, 0, 0]]).bool()}
    loss, _ = recovery_loss(student, teacher, masks)
    altered = SimpleNamespace(projected_semantic=student.projected_semantic.detach().clone(),
                              boundary_logits=student.boundary_logits.detach().clone())
    altered.projected_semantic[~masks["attention_mask"]] = 100000
    altered.boundary_logits[~masks["byte_mask"]] = -100000
    altered_loss, parts = recovery_loss(altered, teacher, masks)
    torch.testing.assert_close(altered_loss, loss)
    assert parts["boundary"][1] == 0
    loss.sum().backward()
    assert teacher.projected_semantic.grad is None and teacher.boundary_logits.grad is None
    assert student.projected_semantic.grad[~masks["attention_mask"]].count_nonzero() == 0
    assert student.boundary_logits.grad[~masks["byte_mask"]].count_nonzero() == 0


def test_planning_preserves_complete_views_and_balances_scenes():
    rows = [{"id": "short", "scene_id": "a", "text": "Code 12345.", "spans": ["never copy targets"]},
            {"id": "long", "scene_id": "a", "text": "🙂 " + "abc def ghi " * 50, "spans": []},
            {"id": "other", "scene_id": "b", "text": "Another notice.", "spans": []}]
    tokenizer = ByteBPETokenizer.train([row["text"] for row in rows], vocab_size=300)
    groups = plan_training_windows(rows, tokenizer, max_tokens=20, overlap_tokens=3)
    assert set(groups) == {"a", "b"}
    for records in groups.values():
        assert sum(r["mass"] for r in records) == pytest.approx(1.)
        assert all("spans" not in record for record in records)
    for row in rows:
        records = [r for r in groups[row["scene_id"]] if r["id"] == row["id"]]
        assert records[0]["source_start"] == 0
        assert records[-1]["source_end"] == len(row["text"])
        assert all(r["text"] == row["text"][r["source_start"]:r["source_end"]] for r in records)
    assert sum(r["mass"] for r in groups["a"] if r["id"] == "long") == pytest.approx(.5)


def row(identifier, split, family, scene):
    return {"id": identifier, "scene_id": scene, "family": family, "split": split,
            "variant": "test", "subject": "", "body": "A plain notice.", "html": "",
            "text": "A plain notice.", "spans": [], "tags": ["unit"]}


def test_data_contract_rejects_split_and_lineage_leaks(tmp_path):
    write_rows(tmp_path / "train.jsonl", [row("a", "train", "train_family", "train_scene")])
    write_rows(tmp_path / "dev.jsonl", [row("b", "dev", "dev_family", "dev_scene")])
    assert len(load_recovery_rows(tmp_path)["train"]) == 1
    write_rows(tmp_path / "dev.jsonl", [row("b", "dev", "dev_family", "train_scene")])
    with pytest.raises(ValueError, match="scene_id"):
        load_recovery_rows(tmp_path)
    write_rows(tmp_path / "dev.jsonl", [row("b", "calibration", "dev_family", "dev_scene")])
    with pytest.raises(ValueError, match="Disallowed splits"):
        load_recovery_rows(tmp_path)


def test_recovery_step_changes_only_factors_and_can_restore(tmp_path, monkeypatch):
    torch.manual_seed(13)
    teacher = tiny_model()
    student = deepcopy(teacher)
    _, factor = replace_ettin_embedding(student, 8)
    frozen = {name: parameter.detach().clone() for name, parameter in student.named_parameters()
              if not parameter.requires_grad}
    batch = {"input_ids": torch.tensor([[1, 5, 7, 2]]),
             "attention_mask": torch.ones((1, 4), dtype=torch.bool),
             "byte_ids": torch.tensor([[65, 66, 67]]), "byte_mask": torch.ones((1, 3), dtype=torch.bool),
             "byte_to_token": torch.tensor([[1, 1, 2]])}
    with torch.no_grad():
        expected = teacher.encode(batch)
    before = {name: value.detach().clone() for name, value in factor.named_parameters()}
    loss, _ = recovery_loss(student.encode(batch), expected, batch)
    loss.mean().backward()
    optimizer = torch.optim.SGD(factor.parameters(), lr=1e-5)
    optimizer.step()
    assert all(not torch.equal(before[name], value) for name, value in factor.named_parameters())
    assert all(torch.equal(value, dict(student.named_parameters())[name]) for name, value in frozen.items())
    assert all(parameter.grad is None for parameter in teacher.parameters())
    source = tmp_path / "source"
    source.mkdir()
    (source / "best.pt").write_bytes(b"unit-only immutable checkpoint fingerprint")
    payload = factor_checkpoint(factor, source, sha256(source / "best.pt"), 1)
    output = tmp_path / "recovered"
    output.mkdir()
    torch.save(payload, output / "best.pt")
    monkeypatch.setattr("otp_specialist.lowrank_train.load_checkpoint",
                        lambda directory, device: (deepcopy(teacher), "tokenizer", {}))
    restored, tokenizer, metadata = load_recovered_checkpoint(output)
    assert tokenizer == "tokenizer" and metadata["step"] == 1
    torch.testing.assert_close(restored.encode(batch).boundary_logits,
                               student.encode(batch).boundary_logits, rtol=0, atol=0)
    (source / "best.pt").write_bytes(b"changed")
    with pytest.raises(ValueError, match="hash mismatch"):
        load_recovered_checkpoint(output)


def test_saved_padding_vector_cannot_silently_change():
    model = tiny_model()
    _, factor = replace_ettin_embedding(deepcopy(model), 8)
    payload = factor_checkpoint(factor, ".", "unit", 0)
    payload["state_dict"]["padding_embedding"].add_(1)
    with pytest.raises(ValueError, match="padding vector"):
        install_saved_factors(model, payload)


def test_one_step_runner_records_controls_and_keeps_source_immutable(tmp_path, monkeypatch):
    data, source = tmp_path / "data", tmp_path / "source"
    source.mkdir()
    (source / "best.pt").write_bytes(b"unit source; loader is substituted")
    expected_hash = sha256(source / "best.pt")
    write_rows(data / "train.jsonl", [row("a", "train", "train_family", "train_scene")])
    write_rows(data / "dev.jsonl", [row("b", "dev", "dev_family", "dev_scene")])
    tokenizer = ByteBPETokenizer.train(["A plain notice."], vocab_size=300)
    torch.manual_seed(31)
    original = tiny_model(vocab_size=300)
    monkeypatch.setattr("otp_specialist.lowrank_train.load_checkpoint",
                        lambda directory, device: (deepcopy(original), tokenizer, {"model_kind": "ettin"}))
    args = SimpleNamespace(output=tmp_path / "output", data=data, backbone=source,
        initial_factors=None, rank=8, steps=1, groups_per_step=1, microbatch_windows=1,
        evaluate_every=1, learning_rate=1e-4, feature_weight=1., boundary_weight=1.,
        max_tokens=32, overlap_tokens=4, threads=1, seed=17, device="cpu")
    result = run(args)
    assert result["status"] == "completed" and result["optimizer_steps"] == 1
    assert result["training_scene_groups_seen"] == result["training_rows_seen"] == 1
    assert sha256(source / "best.pt") == expected_hash
    assert all((args.output / name).exists() for name in
               ("teacher.metrics.json", "initial_rank.metrics.json", "final.pt", "best.pt", "result.json"))

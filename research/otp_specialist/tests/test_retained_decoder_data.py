import pytest
import torch

from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.retained_decoder_data import encode_span_inputs, select_cohorts
from otp_specialist.tokenization import ByteBPETokenizer


def test_selected_training_groups_and_auxiliary_are_disjoint():
    old = [{"id": f"old-{i}-{view}", "scene_id": str(i), "variant": view, "spans": [1]}
           for i in range(8) for view in ("base", "value_substitution", "role_flip", "html")]
    teacher = [{"id": "teacher1", "spans": [1]}, {"id": "teacher2", "spans": [1]},
               {"id": "teacher-empty", "spans": []}]
    cohorts, groups = select_cohorts(old, teacher, groups=2, auxiliary_rows=2)
    assert len(cohorts["common_replay"]) == 8
    assert len(cohorts["audited_teacher_auxiliary"]) == 2
    assert not set(groups) & {r["scene_id"] for r in cohorts["old_auxiliary_control"]}
    with pytest.raises(ValueError, match="four"):
        select_cohorts(old[:-1], teacher, groups=2, auxiliary_rows=2)


def test_capture_reuses_actual_original_pooling_with_unicode_and_empty_spans():
    torch.set_num_threads(1)
    torch.manual_seed(17)
    text = "Use Å007-４２ to sign in."
    code = "Å007-４２"
    tokenizer = ByteBPETokenizer.train([text, "No code here."] * 4, vocab_size=300)
    model = HybridOTPModel(ModelConfig(vocab_size=tokenizer.vocab_size, width=32, hidden=64,
                                       layers=1, heads=4, byte_width=64, dropout=.1)).eval()
    start = text.index(code)
    rows = [{"id": "unicode", "text": text, "spans": [{"start": start, "end": start + len(code),
        "text": code, "purpose": "auth", "status": "current"}]},
        {"id": "empty", "text": "No code here.", "spans": []}]
    cached, error = encode_span_inputs(model, tokenizer, rows)
    assert error == 0
    assert cached[0]["features"].shape == (1, 256)
    assert cached[1]["features"].shape == (0, 256)
    assert not cached[0]["features"].requires_grad
    assert len(model.span_hidden._forward_pre_hooks) == 0
    with pytest.raises(ValueError, match="context"):
        encode_span_inputs(model, tokenizer, [{"id": "long", "text": "未知" * 1000, "spans": []}])

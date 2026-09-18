import pytest
import torch

from otp_specialist.retained_decoder_fit import bound_probability_roundoff, score_cohort


def test_oracle_uses_grouped_mass_and_marks_empty_rows_trivial():
    # The largest subtype is coupon, but the sum of three eligible subtype
    # probabilities is .72. Correct eligibility must not use the argmax class.
    purpose = torch.tensor([[.24, .24, .24, .27, .003, .003, .004],
                            [.9, .02, .02, .02, .02, .01, .01]])
    status = torch.tensor([[.9, .04, .03, .03], [.1, .8, .05, .05]])
    records = [{"id": "two", "features": torch.cat((purpose.log(), status.log()), -1),
                "purpose": torch.tensor([0, 0]), "status": torch.tensor([0, 1])},
               {"id": "empty", "features": torch.empty((0, 11)),
                "purpose": torch.empty(0, dtype=torch.long),
                "status": torch.empty(0, dtype=torch.long)}]
    result = score_cohort(lambda x: (x[:, :7], x[:, 7:]), records)
    assert result["documents"] == 2
    assert result["empty_documents_trivially_correct"] == 1
    assert result["all_gold_span_decisions_correct_documents"] == 2
    assert result["purpose"]["correct"] == 1
    assert result["status"]["correct"] == 2
    assert result["eligibility_without_boundary"]["true_positive"] == 1
    assert result["eligibility_without_boundary"]["true_negative"] == 1
    assert result["per_document"][0]["eligibility_probabilities_without_boundary"] == pytest.approx([.648, .094])
    expected = (-purpose[0, 0].log() - purpose[1, 0].log()
                - .25 * (status[0, 0].log() + status[1, 1].log())) / 4
    assert result["mean_document_training_objective_in_eval_mode"] == pytest.approx(float(expected))


def test_only_tiny_probability_roundoff_is_bounded_without_action_changes():
    values = torch.tensor([-1e-8, .4999, .5001, 1 + 1e-7])
    bounded = bound_probability_roundoff(values)
    assert torch.equal(bounded >= .5, values >= .5)
    assert float(bounded.min()) == 0 and float(bounded.max()) == 1
    for invalid in (float("nan"), float("inf"), 1.001, -.001):
        with pytest.raises(ValueError, match="Materially invalid"):
            bound_probability_roundoff(torch.tensor([invalid]))

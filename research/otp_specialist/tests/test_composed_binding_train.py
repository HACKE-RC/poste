import torch

from otp_specialist.composed_binding import composed_binding_loss
from otp_specialist.composed_binding_train import direct_bottleneck_loss


def example():
    def node(name, token):
        return {"id": name, "token_start": token, "token_end": token}
    record = {"codes": [node("c", 0)], "referents": [node("r0", 1), node("r1", 2)],
              "evidence": [node("e0", 3), node("e1", 4)],
              "edges": [{"type": "code_evidence", "source": "c", "target": "e0"}]}
    matrix = torch.full((1, 4, 2, 5, 5), -4.)
    matrix[0, 0, :, 0, 3] = 4
    matrix[0, 1, :, 0, 1] = 4
    matrix[0, 2, :, 3, 1] = 4
    matrix[0, 2, :, 4, 2] = 4
    return matrix, record


def test_matched_direct_and_path_losses_have_equal_reduction_at_equal_scores():
    matrix, record = example()
    outputs = {"endpoint_logits": matrix}
    direct = direct_bottleneck_loss(outputs, [record])
    path = composed_binding_loss(outputs, [record], annotations_complete=True)
    assert torch.equal(direct, path)
    assert torch.allclose(direct, torch.nn.functional.softplus(torch.tensor(-4.)))
    empty = {"codes": [], "referents": [], "evidence": [], "edges": []}
    combined = {"endpoint_logits": matrix.repeat(2, 1, 1, 1, 1)}
    assert torch.equal(direct_bottleneck_loss(combined, [record, empty]), direct / 2)
    assert torch.equal(composed_binding_loss(combined, [record, empty], annotations_complete=True), path / 2)


def test_matched_objectives_train_different_decision_paths():
    matrix, record = example()
    direct_matrix = matrix.clone().requires_grad_()
    direct_bottleneck_loss({"endpoint_logits": direct_matrix}, [record]).backward()
    assert direct_matrix.grad[:, 0].abs().sum() > 0
    assert not direct_matrix.grad[:, 1:].any()
    path_matrix = matrix.clone().requires_grad_()
    composed_binding_loss({"endpoint_logits": path_matrix}, [record], annotations_complete=True).backward()
    assert not path_matrix.grad[:, 0].any()
    assert path_matrix.grad[:, 1:].abs().sum() > 0

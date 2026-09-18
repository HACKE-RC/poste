from types import SimpleNamespace

from otp_specialist import inference
from otp_specialist.evaluation import evaluate_predictions
from otp_specialist.tokenization import ByteBPETokenizer


def test_complete_windowed_inference_preserves_three_distant_values(monkeypatch):
    values = ["A00123", "B45678", "C00987"]
    text = "login " + values[0] + "\n" + "Ordinary footer. " * 30 + values[1] + "\n" + "Another paragraph. " * 30 + values[2]
    tokenizer = ByteBPETokenizer.train([text], 300)
    seen = []

    def predict(model, tokenizer, rows, device):
        output = []
        for row in rows:
            seen.append(row["text"])
            spans = [{"start": row["text"].index(v), "end": row["text"].index(v) + len(v),
                      "text": v, "score": .99} for v in values if v in row["text"]]
            output.append({"id": row["id"], "spans": spans, "proposals": spans})
        return output

    monkeypatch.setattr(inference, "predict_batch", predict)
    result = inference.predict_rows(SimpleNamespace(eval=lambda: None), tokenizer,
                                    [{"id": "long", "text": text}], max_tokens=48, overlap_tokens=16)
    assert {s["text"] for s in result[0]["spans"]} == set(values)
    assert result[0]["window_count"] > 3
    assert all(text[s["start"]:s["end"]] == s["text"] for s in result[0]["spans"])
    assert seen[-1].endswith(values[-1])
    assert result[0]["latency_ms"] > 0


def test_failed_window_invalidates_the_whole_message(monkeypatch):
    text = "Mail footer. " * 100
    tokenizer = ByteBPETokenizer.train([text], 300)
    calls = 0

    def predict(model, tokenizer, rows, device):
        nonlocal calls
        calls += 1
        if calls == 2:
            raise RuntimeError("simulated failed middle window")
        return [{"id": row["id"], "spans": [], "proposals": []} for row in rows]

    monkeypatch.setattr(inference, "predict_batch", predict)
    result = inference.predict_rows(SimpleNamespace(eval=lambda: None), tokenizer,
                                    [{"id": "long", "text": text}], batch_size=1,
                                    max_tokens=32, overlap_tokens=8)
    assert calls > 2
    assert result[0]["error"] == "RuntimeError"
    assert result[0]["spans"] == []


def test_unresolved_high_score_boundary_cannot_silently_create_a_copy():
    text = "001234 then 567"
    gold = [{"id": "two", "text": text, "spans": [
        {"start": a, "end": b, "text": text[a:b], "purpose": "auth", "status": "current", "eligible": True}
        for a, b in [(0, 6), (12, 15)]]}]
    predicted = [{"id": "two", "spans": [{"start": 0, "end": 6, "text": "001234", "score": .99}],
                  "unresolved": [{"start": 12, "end": 15, "text": "567", "score": .9}]}]
    report = evaluate_predictions(gold, predicted, threshold=.5)
    assert report["summary"]["accepted_single_actions"] == 0
    assert report["summary"]["failure_types"]["unresolved_window_boundary"] == 1

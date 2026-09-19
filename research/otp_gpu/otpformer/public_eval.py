"""Public benchmark evaluation for otpformer-g1 (read-only datasets).

Evaluates a frozen checkpoint on the external benchmarks declared in
research/otp_specialist/PUBLIC_BENCHMARK.md (read-only inputs) and the frozen
independent challenge fixture. No training, threshold search, or checkpoint
selection happens here; threshold is fixed at 0.5.

Metric conventions match the prior campaign's contract: exact code-set action
accuracy, code P/R/F1, incorrect single-copy actions, incorrect pickers,
false positives on no-code messages, all attempted examples in denominators
(failures counted, never dropped).

Gold convention: spans with eligible=true are usable codes.
  0 eligible -> action none; 1 -> copy; >1 -> picker.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import time
from pathlib import Path

import torch
from safetensors.torch import load_file

from .decode import Candidate, action_for, decode
from .model import ModelConfig, OtpFormer, build_attention_bias
from .tokenizer import encode_bytes, load_tokenizer

WINDOW_TOKENS = 1024
WINDOW_BYTES = 4096  # ~4 bytes/token for this tokenizer; windowed by token count
THRESHOLD = 0.5


def sha256_file(path: Path) -> str:
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def load_rows(path: Path) -> list[dict]:
    rows = []
    with Path(path).open() as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            try:
                rows.append(json.loads(line))
            except json.JSONDecodeError as exc:
                raise ValueError(f"corrupt dataset row in {path}: {exc}") from exc
    return rows


def load_model(run_dir: Path, device: torch.device) -> tuple[OtpFormer, object, dict]:
    try:
        cfg_dict = json.loads((run_dir / "checkpoint-best.config.json").read_text())
    except json.JSONDecodeError as exc:
        raise ValueError(f"corrupt checkpoint config in {run_dir}: {exc}") from exc
    cfg = ModelConfig(**cfg_dict)
    model = OtpFormer(cfg).to(device)
    model.load_state_dict(load_file(str(run_dir / "checkpoint-best.safetensors")))
    model.eval()
    tok = load_tokenizer(run_dir / "tokenizer.json")
    return model, tok, cfg.to_dict()


@torch.no_grad()
def predict_message(model: OtpFormer, tok, text: str, device: torch.device,
                    threshold: float = THRESHOLD) -> dict:
    """Windowed prediction over one message. Windows are token-budgeted,
    byte-aligned; candidate spans remapped to source offsets and deduped."""
    raw = text.encode("utf-8")
    tids, byte_spans = encode_bytes(tok, text)
    all_cands: dict[tuple[int, int], Candidate] = {}
    failures: list[str] = []

    # Partition token sequence into windows of at most WINDOW_TOKENS.
    n = len(tids)
    step = WINDOW_TOKENS - 128  # 128-token overlap
    bounds: list[tuple[int, int]] = []
    t0 = 0
    while t0 < n:
        t1 = min(n, t0 + WINDOW_TOKENS)
        bounds.append((t0, t1))
        if t1 == n:
            break
        t0 += step
    if not bounds:
        bounds = [(0, 0)]

    for w0, w1 in bounds:
        if w0 == w1:
            continue
        w_ids = tids[w0:w1]
        w_spans = byte_spans[w0:w1]
        b_lo = w_spans[0][0]
        b_hi = w_spans[-1][1]
        rel_spans = [(s - b_lo, e - b_lo) for s, e in w_spans]
        win_text_bytes = raw[b_lo:b_hi]
        try:
            win_text = win_text_bytes.decode("utf-8", errors="strict")
        except UnicodeDecodeError:
            failures.append("window_not_utf8")
            continue
        ids = torch.tensor([w_ids], device=device)
        bytes_t = torch.tensor([list(win_text_bytes)], device=device)
        tbs = torch.tensor([rel_spans], device=device)
        positions = torch.arange(len(w_ids), device=device).unsqueeze(0)
        doc_ids = torch.zeros_like(ids)
        bias = build_attention_bias(doc_ids)
        try:
            out = model(ids, bytes_t, tbs, positions, bias)
            for c in decode(model, out, win_text, threshold):
                key = (c.start_byte + b_lo, c.end_byte + b_lo)
                prior = all_cands.get(key)
                if prior is None or c.boundary_score > prior.boundary_score:
                    c.start_byte += b_lo
                    c.end_byte += b_lo
                    c.start_char = len(raw[:c.start_byte].decode("utf-8"))
                    c.end_char = len(raw[:c.end_byte].decode("utf-8"))
                    c.text = text[c.start_char:c.end_char]
                    all_cands[key] = c
        except (RuntimeError, IndexError) as exc:
            failures.append(f"window_error:{type(exc).__name__}")
    cands = sorted(all_cands.values(), key=lambda c: c.start_byte)
    action, otps = action_for(list(cands))
    return {"action": action, "codes": sorted(c.text for c in otps),
            "windows": len(bounds), "failures": failures}


def gold_of(row: dict) -> tuple[str, list[str]]:
    eligible = [s["text"] for s in row.get("spans", []) if s.get("eligible")]
    if not eligible:
        return "none", []
    if len(eligible) == 1:
        return "copy", sorted(eligible)
    return "picker", sorted(eligible)


def summarize(rows_out: list[dict]) -> dict:
    messages = len(rows_out)
    positive = sum(1 for r in rows_out if r["gold_action"] != "none")
    no_code = messages - positive
    correct = sum(1 for r in rows_out if r["correct"])
    tp = sum(r["tp"] for r in rows_out)
    fp = sum(r["fp"] for r in rows_out)
    fn = sum(r["fn"] for r in rows_out)
    nc_fp = sum(1 for r in rows_out
                if r["gold_action"] == "none" and r["pred_action"] != "none")
    failures = sum(1 for r in rows_out if r["failures"])
    wrong_single = sum(1 for r in rows_out
                       if r["pred_action"] == "copy" and not r["correct"])
    wrong_picker = sum(1 for r in rows_out
                       if r["pred_action"] == "picker" and not r["correct"])
    prec = tp / max(1, tp + fp)
    rec = tp / max(1, tp + fn)
    return {
        "messages": messages,
        "positive_messages": positive,
        "no_code_messages": no_code,
        "correct_actions": correct,
        "exact_action_accuracy": correct / max(1, messages),
        "true_positive_codes": tp,
        "false_positive_codes": fp,
        "false_negative_codes": fn,
        "code_precision": prec,
        "code_recall": rec,
        "code_f1": 2 * prec * rec / max(1e-9, prec + rec),
        "wrong_single_actions": wrong_single,
        "wrong_picker_actions": wrong_picker,
        "no_code_false_positives": nc_fp,
        "no_code_false_positive_rate": nc_fp / max(1, no_code),
        "failure_messages": failures,
    }


def evaluate_dataset(model: OtpFormer, tok, rows: list[dict],
                     device: torch.device) -> tuple[dict, list[dict]]:
    rows_out = []
    for row in rows:
        pred = predict_message(model, tok, row["text"], device)
        gold_action, gold_codes = gold_of(row)
        pred_codes = pred["codes"]
        correct = pred["action"] == gold_action and (
            gold_action == "none" or pred_codes == gold_codes)
        tp = sum(1 for g in gold_codes if g in pred_codes)
        fn = sum(1 for g in gold_codes if g not in pred_codes)
        fp = sum(1 for p in pred_codes if p not in gold_codes)
        rows_out.append({
            "id": row["id"], "family": row.get("family", ""),
            "tags": row.get("tags", []),
            "gold_action": gold_action, "pred_action": pred["action"],
            "gold_codes": gold_codes, "pred_codes": pred_codes,
            "correct": correct, "tp": tp, "fp": fp, "fn": fn,
            "failures": pred["failures"], "windows": pred["windows"],
        })
    summary = summarize(rows_out)
    # Family slices (cluster grouping per the contract).
    fams: dict[str, list[dict]] = {}
    for r in rows_out:
        fams.setdefault(r["family"], []).append(r)
    family_slice = {f: {"messages": len(rs),
                        "correct_actions": sum(1 for r in rs if r["correct"])}
                    for f, rs in sorted(fams.items())}
    # Direct-context slice (alusci annotation scope tag).
    dc = [r for r in rows_out if "annotation_scope:direct_context" in r["tags"]]
    out = {"summary": summary, "family_exact_actions": family_slice}
    if dc:
        out["primary_direct_context"] = summarize(dc)
    return out, rows_out


def run(argv: list[str] | None = None) -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--run", required=True, type=Path, help="training run dir")
    ap.add_argument("--output", required=True, type=Path)
    ap.add_argument("--datasets", nargs="+", required=True, type=Path,
                    help="read-only dataset JSONL paths")
    ap.add_argument("--limit", type=int, default=0, help="per-dataset row cap (0=all)")
    args = ap.parse_args(argv)

    device = torch.device("cuda" if torch.cuda.is_available() else "cpu")
    model, tok, cfg = load_model(args.run, device)
    args.output.mkdir(parents=True, exist_ok=True)

    report = {
        "recorded_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "threshold": THRESHOLD,
        "model": {
            "run_dir": str(args.run),
            "checkpoint_sha256": sha256_file(args.run / "checkpoint-best.safetensors"),
            "tokenizer_sha256": sha256_file(args.run / "tokenizer.json"),
            "config": cfg,
            "param_count": model.param_count(),
        },
        "device": torch.cuda.get_device_name(0) if device.type == "cuda" else "cpu",
        "datasets": {},
    }
    seen_names: set[str] = set()
    for ds_path in args.datasets:
        name = ds_path.stem
        if name in seen_names:
            name = f"{ds_path.parent.name}-{ds_path.stem}"
        if name in seen_names:
            raise ValueError(f"duplicate dataset name after disambiguation: {name}")
        seen_names.add(name)
        rows = load_rows(ds_path)
        if args.limit:
            rows = rows[: args.limit]
        t0 = time.time()
        metrics, rows_out = evaluate_dataset(model, tok, rows, device)
        elapsed = time.time() - t0
        pred_path = args.output / f"{name}.predictions.jsonl"
        with pred_path.open("w") as f:
            for r in rows_out:
                f.write(json.dumps(r, ensure_ascii=False) + "\n")
        report["datasets"][name] = {
            "source_path": str(ds_path),
            "source_sha256": sha256_file(ds_path),
            "rows": len(rows),
            "elapsed_s": round(elapsed, 2),
            "prediction_sha256": sha256_file(pred_path),
            **metrics,
        }
        print(json.dumps({name: metrics["summary"]}))
    (args.output / "report.json").write_text(
        json.dumps(report, indent=2, sort_keys=True) + "\n")
    print(json.dumps({"report": str(args.output / "report.json")}))


if __name__ == "__main__":
    run()

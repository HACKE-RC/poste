"""Training: from-scratch pretraining + task supervision on packed streams.

Evidence contract: every run writes config.json (full config), manifest.json
(data/tokenizer/code hashes), trace.jsonl (per-step losses), dev
predictions, and the selected checkpoint under runs/<name>/.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import math
import subprocess
import time
from pathlib import Path
from typing import cast

import torch
import torch.nn.functional as F
from safetensors.torch import save_file
from torch.utils.data import DataLoader, Dataset

from .data import Scene, generate, load_scenes, write_dataset
from .decode import action_for, decode
from .model import ModelConfig, OtpFormer, build_attention_bias
from .tokenizer import (dump_manifest, encode_bytes, load_tokenizer,
                        save_tokenizer, train_tokenizer)

MLM_MASK_RATE = 0.30
BG_BOUNDARY_WEIGHT = 0.15
STATUS_LOSS_WEIGHT = 0.25


def git_hash() -> str:
    try:
        return subprocess.run(["git", "rev-parse", "HEAD"], capture_output=True,
                              text=True, check=True).stdout.strip()
    except (subprocess.CalledProcessError, FileNotFoundError):
        return "unknown"


class PackedDataset(Dataset):
    """Tokenized scenes packed into fixed-length streams with doc masking.

    A stream closes when either the token budget (seq_len) or the byte
    budget (max_bytes) would be exceeded, so collate never truncates.
    """

    def __init__(self, scenes: list[Scene], tok, seq_len: int, max_bytes: int):
        self.seq_len = seq_len
        self.streams: list[dict] = []
        ids: list[int] = []
        doc_ids: list[int] = []
        positions: list[int] = []
        # Byte-level supervision lives per document; packed batch carries a
        # list of per-document label payloads alongside the flat tensors.
        docs: list[dict] = []
        stream_bytes = 0
        doc_counter = 0

        def flush() -> None:
            nonlocal ids, doc_ids, positions, docs, stream_bytes
            if not ids:
                return
            pad = self.seq_len - len(ids)
            self.streams.append({
                "ids": ids + [0] * pad,
                "doc_ids": doc_ids + [-1] * pad,
                "positions": positions + [0] * pad,
                "docs": docs,
            })
            ids, doc_ids, positions, docs = [], [], [], []
            stream_bytes = 0

        for sc in scenes:
            tids, byte_spans = encode_bytes(tok, sc.text)
            raw = sc.text.encode("utf-8")
            nb = len(raw)
            if not tids or len(tids) > seq_len or nb > max_bytes:
                continue
            if len(ids) + len(tids) > seq_len or stream_bytes + nb > max_bytes:
                flush()
            base = len(ids)
            ids.extend(tids)
            doc_ids.extend([doc_counter] * len(tids))
            positions.extend(range(len(tids)))
            stream_bytes += nb
            start_lab = [0.0] * nb
            end_lab = [0.0] * nb
            inside_lab = [0.0] * nb
            span_records = []
            char_to_byte = {}
            bpos = 0
            for ci, ch in enumerate(sc.text):
                char_to_byte[ci] = bpos
                bpos += len(ch.encode("utf-8"))
            char_to_byte[len(sc.text)] = bpos
            for sp in sc.spans:
                b0 = char_to_byte[sp.start]
                b1 = char_to_byte[sp.end]
                start_lab[b0] = 1.0
                end_lab[b1 - 1] = 1.0
                for b in range(b0, b1):
                    inside_lab[b] = 1.0
                span_records.append({"b0": b0, "b1": b1, "purpose": sp.purpose,
                                     "status": sp.status})
            docs.append({
                "text": sc.text,
                "token_span": (base, base + len(tids)),
                "byte_spans": byte_spans,
                "bytes": list(raw),
                "start_lab": start_lab, "end_lab": end_lab,
                "inside_lab": inside_lab, "spans": span_records,
                "action": sc.action,
            })
            doc_counter += 1
        flush()

    def __len__(self) -> int:
        return len(self.streams)

    def __getitem__(self, i: int) -> dict:
        return self.streams[i]


def collate(streams: list[dict], seq_len: int, max_bytes: int) -> dict:
    """Collate packed streams; concat per-doc byte arrays with offsets."""
    B = len(streams)
    ids = torch.tensor([s["ids"] for s in streams], dtype=torch.long)
    doc_ids = torch.tensor([s["doc_ids"] for s in streams], dtype=torch.long)
    positions = torch.tensor([s["positions"] for s in streams], dtype=torch.long)
    # Byte arrays per stream: concatenate doc bytes, pad to max_bytes.
    bytes_t = torch.zeros(B, max_bytes, dtype=torch.long)
    # token_byte_spans: (B, seq_len, 2) into the stream-level byte array.
    tbs = torch.zeros(B, seq_len, 2, dtype=torch.long)
    start_lab = torch.zeros(B, max_bytes)
    end_lab = torch.zeros(B, max_bytes)
    inside_lab = torch.zeros(B, max_bytes)
    byte_valid = torch.zeros(B, max_bytes, dtype=torch.bool)
    span_records: list[list[dict]] = []
    docs_meta: list[list[dict]] = []
    for b, s in enumerate(streams):
        off = 0
        recs = []
        metas = []
        for d in s["docs"]:
            nb = len(d["bytes"])
            bytes_t[b, off : off + nb] = torch.tensor(d["bytes"], dtype=torch.long)
            byte_valid[b, off : off + nb] = True
            start_lab[b, off : off + nb] = torch.tensor(d["start_lab"])
            end_lab[b, off : off + nb] = torch.tensor(d["end_lab"])
            inside_lab[b, off : off + nb] = torch.tensor(d["inside_lab"])
            t0, t1 = d["token_span"]
            for ti, (bs, be) in enumerate(d["byte_spans"]):
                tbs[b, t0 + ti, 0] = off + bs
                tbs[b, t0 + ti, 1] = off + be
            for sp in d["spans"]:
                recs.append({"b0": off + sp["b0"], "b1": off + sp["b1"],
                             "purpose": sp["purpose"], "status": sp["status"]})
            metas.append({"text": d["text"], "byte_offset": off,
                          "action": d["action"]})
            off += nb
        span_records.append(recs)
        docs_meta.append(metas)
    return {"ids": ids, "doc_ids": doc_ids, "positions": positions,
            "bytes": bytes_t, "token_byte_spans": tbs,
            "start_lab": start_lab, "end_lab": end_lab,
            "inside_lab": inside_lab, "byte_valid": byte_valid,
            "spans": span_records, "docs": docs_meta}


def mask_tokens(ids: torch.Tensor, doc_ids: torch.Tensor, mask_id: int,
                vocab_size: int, rng: torch.Generator) -> tuple[torch.Tensor, torch.Tensor]:
    """BERT-style masking at 30%; labels -100 outside mask/padding."""
    labels = torch.where(doc_ids >= 0, ids, torch.full_like(ids, -100))
    prob = torch.rand(ids.shape, generator=rng, device=ids.device)
    sel = (prob < MLM_MASK_RATE) & (doc_ids >= 0)
    labels = torch.where(sel, ids, torch.full_like(ids, -100))
    r = torch.rand(ids.shape, generator=rng, device=ids.device)
    out = ids.clone()
    out[sel & (r < 0.8)] = mask_id
    rand_tok = torch.randint(0, vocab_size, ids.shape, generator=rng,
                             device=ids.device)
    out[sel & (r >= 0.8) & (r < 0.9)] = rand_tok[sel & (r >= 0.8) & (r < 0.9)]
    return out, labels


def lr_at(step: int, total: int, peak: float) -> float:
    """Warmup-stable-decay: 5% warmup, constant, cosine decay final 20%."""
    warm = max(1, total // 20)
    decay_start = (total * 4) // 5
    if step < warm:
        return peak * step / warm
    if step < decay_start:
        return peak
    t = (step - decay_start) / max(1, total - decay_start)
    return peak * 0.5 * (1.0 + math.cos(math.pi * t))


PURPOSE_IDX = {"otp": 0, "decoy": 1}
STATUS_IDX = {"active": 0, "expired": 1, "uncertain": 2}


def train_step(model: OtpFormer, batch: dict, mask_id: int, cfg: ModelConfig,
               rng: torch.Generator, device: torch.device) -> dict[str, torch.Tensor]:
    ids = batch["ids"].to(device)
    doc_ids = batch["doc_ids"].to(device)
    positions = batch["positions"].to(device)
    bytes_t = batch["bytes"].to(device)
    tbs = batch["token_byte_spans"].to(device)
    byte_valid = batch["byte_valid"].to(device)

    m_in, m_labels = mask_tokens(ids, doc_ids, mask_id, cfg.vocab_size, rng)
    bias = build_attention_bias(doc_ids)
    out = model(m_in, bytes_t, tbs, positions, bias)

    # MLM loss
    mlm_loss = F.cross_entropy(out["mlm"].view(-1, cfg.vocab_size),
                               m_labels.view(-1), ignore_index=-100)

    # Boundary BCE over valid bytes, background down-weighted.
    def bce(logits: torch.Tensor, labels: torch.Tensor) -> torch.Tensor:
        w = torch.where(labels > 0, torch.ones_like(labels),
                        torch.full_like(labels, BG_BOUNDARY_WEIGHT))
        loss_map = F.binary_cross_entropy_with_logits(
            logits, labels, reduction="none", weight=w)
        if byte_valid.any().item():
            return loss_map[byte_valid].mean()
        return loss_map.mean() * 0.0

    b_loss = (bce(out["start"], batch["start_lab"].to(device))
              + bce(out["end"], batch["end_lab"].to(device))
              + bce(out["inside"], batch["inside_lab"].to(device)))

    # Span-level losses on gold spans.
    fused = out["fused"]
    r_loss = torch.zeros((), device=device)
    p_loss = torch.zeros((), device=device)
    s_loss = torch.zeros((), device=device)
    n_spans = 0
    for b, recs in enumerate(batch["spans"]):
        if not recs:
            continue
        span_t = torch.tensor([[r["b0"], r["b1"]] for r in recs],
                              device=device).unsqueeze(0)
        pooled = model.span_features(fused[b : b + 1], span_t)[0]
        logits = model.span_logits(pooled)
        p_target = torch.tensor([PURPOSE_IDX[r["purpose"]] for r in recs],
                                device=device)
        s_target = torch.tensor([STATUS_IDX[r["status"]] for r in recs],
                                device=device)
        p_loss = p_loss + F.cross_entropy(logits["purpose"], p_target)
        s_loss = s_loss + F.cross_entropy(logits["status"], s_target)
        # Rerank: gold spans are positives; hard negatives = decoy spans.
        r_target = torch.tensor([1.0 if r["purpose"] == "otp" else 0.0
                                 for r in recs], device=device)
        r_loss = r_loss + F.binary_cross_entropy_with_logits(
            logits["rerank"], r_target)
        n_spans += 1
    if n_spans:
        p_loss = p_loss / n_spans
        s_loss = s_loss / n_spans
        r_loss = r_loss / n_spans

    total = mlm_loss + b_loss + p_loss + STATUS_LOSS_WEIGHT * s_loss + r_loss
    return {"total": total, "mlm": mlm_loss.detach(), "boundary": b_loss.detach(),
            "purpose": p_loss.detach(), "status": s_loss.detach(),
            "rerank": r_loss.detach()}


@torch.no_grad()
def evaluate(model: OtpFormer, scenes: list[Scene], tok, device: torch.device,
             threshold: float = 0.5) -> dict:
    """Dev evaluation: exact-action accuracy + code P/R/F1 + predictions."""
    model.eval()
    rows = []
    exact = 0
    tp = fp = fn = 0
    for sc in scenes:
        tids, byte_spans = encode_bytes(tok, sc.text)
        raw = sc.text.encode("utf-8")
        ids = torch.tensor([tids], device=device)
        bytes_t = torch.tensor([list(raw)], device=device)
        tbs = torch.tensor([byte_spans], device=device)
        positions = torch.arange(len(tids), device=device).unsqueeze(0)
        doc_ids = torch.zeros_like(ids)
        bias = build_attention_bias(doc_ids)
        out = model(ids, bytes_t, tbs, positions, bias)
        cands = decode(model, out, sc.text, threshold)
        action, otps = action_for(cands)
        pred_texts = sorted(c.text for c in otps)
        gold_otps = sorted(s.text for s in sc.spans
                           if s.purpose == "otp" and s.status == "active")
        gold_action = sc.action
        ok_action = action == gold_action and (
            gold_action == "none" or pred_texts == gold_otps)
        if ok_action:
            exact += 1
        for g in gold_otps:
            if g in pred_texts:
                tp += 1
            else:
                fn += 1
        for p in pred_texts:
            if p not in gold_otps:
                fp += 1
        rows.append({"id": sc.id, "gold_action": gold_action,
                     "pred_action": action, "gold": gold_otps,
                     "pred": pred_texts, "exact": ok_action})
    n = max(1, len(scenes))
    prec = tp / max(1, tp + fp)
    rec = tp / max(1, tp + fn)
    f1 = 2 * prec * rec / max(1e-9, prec + rec)
    return {"exact_action_accuracy": exact / n, "code_precision": prec,
            "code_recall": rec, "code_f1": f1, "n": len(scenes),
            "predictions": rows}


def run(argv: list[str] | None = None) -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--output", required=True, type=Path)
    ap.add_argument("--data", type=Path, default=None,
                    help="existing dataset dir; generated fresh if absent")
    ap.add_argument("--train-scenes", type=int, default=8000)
    ap.add_argument("--dev-scenes", type=int, default=256)
    ap.add_argument("--seed", type=int, default=17)
    ap.add_argument("--steps", type=int, default=600)
    ap.add_argument("--batch-size", type=int, default=8)
    ap.add_argument("--seq-len", type=int, default=1024)
    ap.add_argument("--max-bytes", type=int, default=4096)
    ap.add_argument("--lr", type=float, default=3e-4)
    ap.add_argument("--size", choices=["small", "base"], default="small")
    ap.add_argument("--compile", action="store_true")
    args = ap.parse_args(argv)

    torch.manual_seed(args.seed)
    device = torch.device("cuda" if torch.cuda.is_available() else "cpu")
    run_dir = args.output
    run_dir.mkdir(parents=True, exist_ok=True)

    # --- data ---
    data_dir = args.data
    if data_dir is None or not (data_dir / "train.jsonl").exists():
        data_dir = run_dir / "dataset"
        scenes = generate(args.train_scenes, args.dev_scenes, 0, args.seed)
        data_manifest = write_dataset(scenes, data_dir)
    else:
        data_manifest = {"splits": {
            s: {"path": str(data_dir / f"{s}.jsonl"),
                "sha256": hashlib.sha256(
                    (data_dir / f"{s}.jsonl").read_bytes()).hexdigest()}
            for s in ["train", "dev"]}}
    train_scenes = load_scenes(data_dir / "train.jsonl")
    dev_scenes = load_scenes(data_dir / "dev.jsonl")

    # --- tokenizer (training text only) ---
    tok_path = run_dir / "tokenizer.json"
    if tok_path.exists():
        tok = load_tokenizer(tok_path)
        tok_hash = hashlib.sha256(tok_path.read_bytes()).hexdigest()
    else:
        tok = train_tokenizer([s.text for s in train_scenes])
        tok_hash = save_tokenizer(tok, tok_path)

    cfg = ModelConfig.g1_small() if args.size == "small" else ModelConfig.g1_base()
    model = OtpFormer(cfg).to(device)
    if args.compile:
        model = cast(OtpFormer, torch.compile(model))

    ds = PackedDataset(train_scenes, tok, args.seq_len, args.max_bytes)
    dl = DataLoader(ds, batch_size=args.batch_size, shuffle=True,
                    collate_fn=lambda b: collate(b, args.seq_len, args.max_bytes))

    mask_id = cfg.vocab_size  # reserve id == vocab_size? embeddings sized vocab_size
    # Use a real in-vocab token as [MASK]: the tokenizer has no explicit mask;
    # use id 0 and note it in config (from-scratch vocab: id 0 is arbitrary).
    mask_id = 0

    opt = torch.optim.AdamW(model.parameters(), lr=args.lr, weight_decay=0.01)
    rng = torch.Generator(device=device)
    rng.manual_seed(args.seed)

    dump_manifest({
        "config": {**{k: str(v) if isinstance(v, Path) else v
                      for k, v in vars(args).items()},
                   "model": cfg.to_dict(), "mask_id": mask_id},
        "data": data_manifest,
        "tokenizer": {"path": str(tok_path), "sha256": tok_hash},
        "code_git": git_hash(),
        "param_count": model.param_count(),
        "device": torch.cuda.get_device_name(0) if device.type == "cuda" else "cpu",
    }, run_dir / "manifest.json")

    trace_f = (run_dir / "trace.jsonl").open("w")
    t0 = time.time()
    step = 0
    best = -1.0
    model.train()
    while step < args.steps:
        for batch in dl:
            if step >= args.steps:
                break
            lr = lr_at(step, args.steps, args.lr)
            for g in opt.param_groups:
                g["lr"] = lr
            opt.zero_grad(set_to_none=True)
            with torch.autocast("cuda", dtype=torch.bfloat16,
                                enabled=device.type == "cuda"):
                losses = train_step(model, batch, mask_id, cfg, rng, device)
            losses["total"].backward()
            torch.nn.utils.clip_grad_norm_(model.parameters(), 1.0)
            opt.step()
            row = {"step": step, "lr": lr,
                   **{k: v.item() for k, v in losses.items()}}
            trace_f.write(json.dumps(row) + "\n")
            step += 1
            if step % 50 == 0:
                model.eval()
                dev = evaluate(model, dev_scenes[:64], tok, device)
                model.train()
                row = {"step": step, "dev": {k: v for k, v in dev.items()
                                             if k != "predictions"}}
                trace_f.write(json.dumps(row) + "\n")
                score = dev["exact_action_accuracy"]
                if score > best:
                    best = score
                    save_file(model.state_dict(), str(run_dir / "checkpoint-best.safetensors"))
                    (run_dir / "checkpoint-best.config.json").write_text(
                        json.dumps(cfg.to_dict(), indent=2) + "\n")
                    dump_manifest({k: v for k, v in dev.items()
                                   if k != "predictions"},
                                  run_dir / "dev-metrics.json")
                    (run_dir / "dev-predictions.jsonl").write_text(
                        "".join(json.dumps(r, ensure_ascii=False) + "\n"
                                for r in dev["predictions"]))
            if step % 25 == 0:
                trace_f.flush()
    trace_f.write(json.dumps({"done": True, "steps": step,
                              "wall_s": time.time() - t0,
                              "best_exact_action": best}) + "\n")
    trace_f.close()
    save_file(model.state_dict(), str(run_dir / "checkpoint-last.safetensors"))
    (run_dir / "checkpoint-last.config.json").write_text(
        json.dumps(cfg.to_dict(), indent=2) + "\n")
    print(json.dumps({"run": str(run_dir), "best_exact_action": best,
                      "wall_s": round(time.time() - t0, 1)}))


if __name__ == "__main__":
    run()

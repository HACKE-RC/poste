"""Observe source-memory attention mass on the frozen native QA diagnostic.

No fitting, selection, threshold changes, or OTP inference. Both final-query
paths reuse source/question prefixes; no extra source encoding per path.
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path

import torch

from . import semantic_otp_transfer as base
from . import semantic_qa_train as qa
from .experiment import read_rows, sha256, write_json
from .semantic_qa_interaction import InteractionQAModel, _prefix, _qkv, memory_query_layer


def source_mass(query, own_key, source_key, query_mask, source_mask, subset=None):
    """Per [batch,head,query token] mass assigned to source keys."""
    scale = query.shape[-1] ** -.5
    own = (query @ own_key.transpose(-2, -1)) * scale
    source = (query @ source_key.transpose(-2, -1)) * scale
    own = own.masked_fill(~query_mask[:, None, None], -torch.inf).logsumexp(-1)
    source = source.masked_fill(~source_mask[:, None, None], -torch.inf)
    total_source = source.logsumexp(-1)
    if subset is not None:
        if subset.shape != source_mask.shape or subset.dtype != torch.bool or bool((subset & ~source_mask).any()):
            raise ValueError("Source mass subset must be contained in active source")
        source = source.masked_fill(~subset[:, None, None], -torch.inf)
    return torch.exp(source.logsumexp(-1) - torch.logaddexp(own, total_source))


def run(checkpoint_path, run_path, output):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require new output and CUDA")
    completion_path = run_path / "completion.json"
    complete = json.loads(completion_path.read_text())
    relative = str(checkpoint_path.relative_to(run_path))
    if complete.get("complete") is not True or complete.get("smoke") is not False:
        raise ValueError("Require completed full native QA run")
    base.verify({str(run_path / "config.json"): complete["artifacts"]["config.json"]})
    config = json.loads((run_path / "config.json").read_text())
    manifest = config["preparation"]
    protocol = config["protocol"]
    dev_path = qa.PROJECT / protocol["inputs"]["dev"]["path"]
    frozen = {str(checkpoint_path): complete["artifacts"][relative],
              str(run_path / "config.json"): complete["artifacts"]["config.json"],
              str(completion_path): sha256(completion_path), str(dev_path): protocol["inputs"]["dev"]["sha256"]}
    base.verify(frozen | manifest["source_sha256"])
    rows = read_rows(dev_path)
    if len(rows) != 1024:
        raise ValueError("Require unchanged fixed1024 QA rows")
    saved = torch.load(checkpoint_path, map_location="cpu", weights_only=True)
    if (saved.get("model_kind") != "semantic_qa_interaction_v1" or saved.get("cumulative_step") != 6000
            or saved.get("protocol_sha256") != manifest["protocol_sha256"]):
        raise ValueError("Require registered fixed continuation final")
    model = InteractionQAModel(saved["backbone_config"], saved["head_config"], mode=saved["mode"])
    model.load_state_dict(saved["model_state"], strict=True)
    model.cuda().eval()
    output.mkdir(parents=True)
    records = []
    with torch.inference_mode(), (output / "attempts.jsonl").open("x") as trace:
        for offset in range(0, len(rows), 32):
            chunk = rows[offset:offset+32]
            trace.write(json.dumps({"event":"attempt", "ids":[r["id"] for r in chunk]})+'\n')
            trace.flush()
            inputs, _ = qa.collate(chunk, manifest["pad_id"], bos_id=manifest["bos_id"])
            sh, sm, sr = _prefix(model.backbone, inputs["source_ids"], inputs["source_mask"])
            qh, qm, qr = _prefix(model.backbone, inputs["query_ids"], inputs["query_mask"])
            layer = model.backbone.layers[-1]
            kind = layer.attention_type
            q, ownk, _ = _qkv(layer.attn, layer.attn_norm(qh), qr[kind])
            _, sourcek, _ = _qkv(layer.attn, layer.attn_norm(sh), sr[kind])
            mass = source_mass(q, ownk, sourcek, inputs["query_mask"], inputs["source_mask"])
            mask = inputs["query_mask"][:, None]
            means = (mass * mask).sum(-1) / mask.sum(-1)
            content_mass = source_mass(q, ownk, sourcek, inputs["query_mask"], inputs["source_mask"], inputs["token_mask"])
            content_means = (content_mass * mask).sum(-1) / mask.sum(-1)
            independent = model.backbone.final_norm(layer(qh, attention_mask=qm[kind], position_embeddings=qr[kind]))
            memory = model.backbone.final_norm(memory_query_layer(layer, qh, sh, inputs["query_mask"],
                inputs["source_mask"], qr[kind], sr[kind], qm[kind]))
            active = inputs["query_mask"][..., None]
            delta = ((memory-independent)*active).square().sum((1,2)).sqrt()
            norm = (independent*active).square().sum((1,2)).sqrt()
            if not torch.isfinite(means).all() or not torch.isfinite(delta/norm).all():
                raise ValueError("Nonfinite diagnostic; do not silently drop examples")
            for row, heads, content, difference in zip(chunk, means.cpu().tolist(), content_means.cpu().tolist(), (delta/norm).cpu().tolist(), strict=True):
                records.append({"id":row["id"], "source_mass_by_head":heads, "source_content_mass_by_head":content,
                                "relative_final_query_change":difference})
            trace.write(json.dumps({"event":"complete", "rows":len(chunk)})+'\n')
            trace.flush()
    base.verify(frozen | manifest["source_sha256"])
    write_json(output / "results.json", {"attempted":len(rows), "scored":len(records), "errors":0,
        "records":records, "inputs":frozen, "probe_source_sha256":sha256(Path(__file__)),
        "mean_source_mass_by_head":[sum(r['source_mass_by_head'][h] for r in records)/len(records) for h in range(means.shape[1])],
        "mean_source_content_mass_by_head":[sum(r['source_content_mass_by_head'][h] for r in records)/len(records) for h in range(means.shape[1])],
        "mean_relative_final_query_change":sum(r['relative_final_query_change'] for r in records)/len(records),
        "prefix_pair_forwards":len(records), "final_query_paths_per_pair":2, "cpu_model_calls":0,
        "limits":"Unweighted mean of per-example active-query-token means; attention mass is not a causal attribution. Both paths use identical checkpoint weights; no training or quality selection."})


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--checkpoint',type=Path,required=True)
    parser.add_argument('--run',type=Path,required=True)
    parser.add_argument('--output',type=Path,required=True)
    args=parser.parse_args()
    if args.output.exists(): parser.error('Output exists; preserve the previous attempt')
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision('highest')
    torch.backends.cuda.matmul.allow_tf32=False
    torch.backends.cudnn.allow_tf32=False
    try:
        run(args.checkpoint,args.run,args.output)
    except Exception as exc:
        if args.output.exists(): write_json(args.output/'failure.json',{'error':f'{type(exc).__name__}: {exc}', 'complete':False})
        raise


if __name__=='__main__': main()

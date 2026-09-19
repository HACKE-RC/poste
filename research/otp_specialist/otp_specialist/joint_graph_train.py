"""Fixed CUDA capacity canary for a clean pretrained joint source graph."""
from __future__ import annotations

import argparse
from dataclasses import asdict
import json
from pathlib import Path
import shutil
import time

import torch

from .experiment import read_rows, sha256, write_json, write_rows
from .joint_graph_data import make_graph_targets
from .joint_graph_evaluate import evaluate_graph
from .joint_graph_model import JointGraphModel, joint_graph_loss
from .pretrained import EttinConfig, EttinTokenizer

PROJECT = Path(__file__).resolve().parents[1]
SOURCE_NAMES = ("joint_graph_train.py", "joint_graph_evaluate.py", "joint_graph_data.py",
                "joint_graph_model.py", "joint_graph_decode.py", "pretrained.py", "model.py",
                "schema.py", "tokenization.py", "source_alignment.py", "decoding.py",
                "experiment.py", "relational_surface_metrics.py")


def lr_scale(step, updates=1000, warmup=100):
    if not 1 <= step <= updates or not 0 < warmup < updates:
        raise ValueError("Invalid registered schedule position")
    return max(0., min(step / warmup, (updates - step) / (updates - warmup)))


def backbone_matches(model, upstream):
    """Verify all loaded encoder tensors, allowing the upstream MLM prefix only."""
    state = model.backbone.state_dict()
    prefixes = [prefix for prefix in ("", "model.") if all(prefix + key in upstream for key in state)]
    if len(prefixes) != 1:
        raise ValueError("Cannot identify exact upstream backbone keys")
    prefix = prefixes[0]
    if any(not torch.equal(value.detach().cpu(), upstream[prefix + key]) for key, value in state.items()):
        raise ValueError("Initial encoder differs from the clean pretrained artifact")
    return {"exact": True, "tensors": len(state), "upstream_prefix": prefix,
            "parameters": sum(p.numel() for p in model.backbone.parameters())}


def move(values):
    return {key: value.cuda() if isinstance(value, torch.Tensor) else value for key, value in values.items()}


def run(output, protocol_path):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require new output directory and CUDA; no CPU fallback")
    output.mkdir(parents=True)
    protocol = json.loads(protocol_path.read_text())
    if protocol["name"] != "joint_graph_capacity_v1" or protocol["arms"] != ["joint_graph"]:
        raise ValueError("Unexpected prospective protocol")
    recipe = protocol["training"]
    data = PROJECT / protocol["data_directory"]
    manifest_path = data / "manifest.json"
    if sha256(manifest_path) != protocol["data_manifest_sha256"]:
        raise ValueError("Source manifest changed")
    manifest = json.loads(manifest_path.read_text())
    input_hashes = {str(data / name): digest for name, digest in manifest["files_sha256"].items()}
    fresh_path = PROJECT / protocol["fresh_batches_path"]
    snapshot = (Path.home() / ".cache/huggingface/hub/models--jhu-clsp--ettin-encoder-17m/snapshots" /
                protocol["initialization"]["revision"])
    upstream_path = snapshot / "pytorch_model.bin"
    input_hashes.update({str(manifest_path): protocol["data_manifest_sha256"],
                        str(fresh_path): protocol["fresh_batches_sha256"],
                        str(upstream_path): protocol["initialization"]["upstream_model_sha256"],
                        str(protocol_path): sha256(protocol_path)})
    if any(sha256(Path(path)) != digest for path, digest in input_hashes.items()):
        raise ValueError("Frozen source/input changed")
    for path in snapshot.iterdir():
        if path.is_file():
            input_hashes[str(path)] = sha256(path)
    sources = {name: sha256(Path(__file__).parent / name) for name in SOURCE_NAMES}
    (output / "sources").mkdir()
    for name in sources:
        shutil.copyfile(Path(__file__).parent / name, output / "sources" / name)
    shutil.copyfile(fresh_path, output / "fresh-batches.jsonl")
    tokenizer = EttinTokenizer.from_pretrained(protocol["initialization"]["model_id"],
                                               protocol["initialization"]["revision"])
    tokenizer.save(output / "tokenizer")
    tokenizer_hashes = {str(p.relative_to(output)): sha256(p) for p in (output / "tokenizer").rglob("*") if p.is_file()}
    fresh = read_rows(fresh_path)
    if len(fresh) != recipe["updates"]:
        raise ValueError("Frozen exposure count differs")
    prepared = []
    for step, record in enumerate(fresh, 1):
        rows = record["rows"]
        if record["step"] != step or len(rows) != recipe["views_per_batch"]:
            raise ValueError("Frozen batch order/count differs")
        batch = tokenizer.encode_batch([row["text"] for row in rows])
        if int(batch["attention_mask"].sum(1).max()) > 512:
            raise ValueError("Complete training source exceeds the token cap")
        prepared.append(batch)
    torch.manual_seed(protocol["seed"])
    model = JointGraphModel(EttinConfig(dropout=0.), rank=protocol["initialization"]["rank"], load_pretrained=True).cuda()
    upstream = torch.load(upstream_path, map_location="cpu", weights_only=True)
    parity = backbone_matches(model, upstream)
    del upstream
    if not all(parameter.requires_grad for parameter in model.parameters()):
        raise ValueError("All backbone and graph parameters must be trainable")
    model_config = {"ettin": asdict(model.config), "rank": model.rank}
    torch.save({"model_kind": "joint_graph_v1", "model_config": model_config,
                "model_state": {key: value.detach().cpu() for key, value in model.state_dict().items()}}, output / "initial.pt")
    config = {"protocol_sha256": sha256(protocol_path), "input_sha256": input_hashes,
              "source_sha256": sources, "tokenizer_files": tokenizer_hashes,
              "initial_sha256": sha256(output / "initial.pt"), "initial_backbone": parity,
              "recipe": recipe, "model_config": model_config, "cpu_model_calls": 0,
              "parameters": sum(p.numel() for p in model.parameters()),
              "new_head_parameters": sum(p.numel() for name, p in model.named_parameters() if not name.startswith("backbone.")),
              "gpu": {"name": torch.cuda.get_device_name(), "free_total_bytes": list(torch.cuda.mem_get_info())}}
    write_json(output / "config.json", config)
    encoder = [p for name, p in model.named_parameters() if name.startswith("backbone.")]
    heads = [p for name, p in model.named_parameters() if not name.startswith("backbone.")]
    peaks = [recipe["encoder_learning_rate"], recipe["head_learning_rate"]]
    optimizer = torch.optim.AdamW([{"params": encoder, "lr": peaks[0]}, {"params": heads, "lr": peaks[1]}],
                                 betas=tuple(recipe["betas"]), eps=recipe["epsilon"], weight_decay=recipe["weight_decay"])
    model.train()
    torch.cuda.reset_peak_memory_stats()
    torch.cuda.synchronize()
    started = time.perf_counter()
    source_tokens = source_bytes = 0
    with (output / "steps.jsonl").open("w") as trace:
        for step, (record, cpu_batch) in enumerate(zip(fresh, prepared, strict=True), 1):
            if time.perf_counter() - started >= recipe["wall_cap_seconds"]:
                raise TimeoutError("Registered training-loop cap reached")
            targets = move(make_graph_targets(record["rows"], cpu_batch))
            batch = move(cpu_batch)
            scale = lr_scale(step, recipe["updates"], recipe["warmup_updates"])
            for group, peak in zip(optimizer.param_groups, peaks, strict=True):
                group["lr"] = peak * scale
            optimizer.zero_grad(set_to_none=True)
            outputs = model(batch)
            loss, terms = joint_graph_loss(outputs, targets)
            loss.backward()
            norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
            optimizer.step()
            ntokens, nbytes = int(cpu_batch["attention_mask"].sum()), int(cpu_batch["byte_mask"].sum())
            source_tokens += ntokens
            source_bytes += nbytes
            item = {"step": step, "view_ids": [row["id"] for row in record["rows"]],
                    "root_indices": record["root_indices"], "source_tokens": ntokens, "source_bytes": nbytes,
                    "learning_rates": [group["lr"] for group in optimizer.param_groups], "gradient_norm": float(norm),
                    "losses": {key: float(value.detach()) for key, value in terms.items()}}
            trace.write(json.dumps(item, allow_nan=False) + "\n")
            trace.flush()
            if step == 1 or step % 100 == 0:
                print(json.dumps({"step": step, "losses": item["losses"]}), flush=True)
    torch.cuda.synchronize()
    elapsed = time.perf_counter() - started
    if elapsed > recipe["wall_cap_seconds"]:
        raise TimeoutError("Training loop exceeded its cap")
    torch.save({"model_kind": "joint_graph_v1", "model_config": model_config,
                "model_state": {key: value.detach().cpu() for key, value in model.state_dict().items()},
                "step": step, "protocol_sha256": config["protocol_sha256"], "initial_sha256": config["initial_sha256"]}, output / "final.pt")
    training = {"steps": step, "source_tokens": source_tokens, "source_bytes": source_bytes,
                "training_seconds": elapsed, "encoder_calls": step, "peak_allocated_bytes": torch.cuda.max_memory_allocated(),
                "final_sha256": sha256(output / "final.pt"), "steps_sha256": sha256(output / "steps.jsonl")}
    write_json(output / "training.json", training)
    del optimizer, prepared, fresh, outputs, targets, batch
    evaluations = {}
    expected_pairs = {"train": 558, "held-composition": 148, "held-wording": 150}
    for name in protocol["evaluation"]["splits"]:
        programs = read_rows(data / (name + ".programs.jsonl"))
        observed = evaluate_graph(model, tokenizer, programs)
        if observed["swap"]["actual_status"]["pairs"] != expected_pairs[name]:
            raise ValueError("Source-defined swap denominator differs")
        write_rows(output / (name + ".predictions.jsonl"), observed.pop("predictions"))
        write_rows(output / (name + ".diagnostics.jsonl"), observed.pop("diagnostics"))
        write_json(output / (name + ".metrics.json"), observed)
        evaluations[name] = {"actions": observed["actions"]["summary"], "diagnostics": observed["summary"],
                             "swap": {key: {k: v for k, v in value.items() if k != "records"} for key, value in observed["swap"].items()},
                             "encoder_calls": observed["encoder_calls"]}
        print(json.dumps({"split": name, **evaluations[name]}), flush=True)
    source_unchanged = all(sha256(Path(__file__).parent / name) == digest == sha256(output / "sources" / name)
                           for name, digest in sources.items())
    input_unchanged = all(sha256(Path(path)) == digest for path, digest in input_hashes.items())
    input_unchanged &= all(sha256(output / name) == digest for name, digest in tokenizer_hashes.items())
    input_unchanged &= sha256(output / "fresh-batches.jsonl") == protocol["fresh_batches_sha256"]
    errors = sum(result["actions"]["error_views"] for result in evaluations.values())
    oracle_errors = sum(result["diagnostics"]["oracle_errors"] for result in evaluations.values())
    gate = (errors == 0 and oracle_errors == 0 and evaluations["train"]["swap"]["actual_status"]["accuracy"] >= .95
            and evaluations["held-composition"]["swap"]["actual_status"]["accuracy"] >= .8)
    complete = {"complete": source_unchanged and input_unchanged, "sources_unchanged": source_unchanged,
                "inputs_unchanged": input_unchanged, "training": training, "evaluation": evaluations,
                "errors": errors, "oracle_errors": oracle_errors, "capacity_gate_passed": gate, "cpu_model_calls": 0,
                "config_sha256": sha256(output / "config.json"), "protocol_sha256": config["protocol_sha256"]}
    write_json(output / "completion.json", complete)
    if not complete["complete"]:
        raise ValueError("Frozen source/input closure changed")
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--protocol", type=Path, default=PROJECT / "experiments/joint_graph_capacity_v1.json")
    args = parser.parse_args()
    output = args.output if args.output.is_absolute() else PROJECT / args.output
    protocol = args.protocol if args.protocol.is_absolute() else PROJECT / args.protocol
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    try:
        result = run(output, protocol)
    except Exception as error:
        if output.exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__, "message": str(error)})
        raise
    print(json.dumps({"complete": result["complete"], "capacity_gate_passed": result["capacity_gate_passed"]}), flush=True)


if __name__ == "__main__":
    main()

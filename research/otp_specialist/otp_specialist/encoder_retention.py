"""Training-only retention losses and immutable historical-head target cache.

The student always uses live full-context features. Only the detached teacher
logits use the original span cache. No auxiliary row receives retention labels.
"""

from __future__ import annotations

import copy
import hashlib
import json
import os
from pathlib import Path
import time

import torch
from torch.nn import functional as F

from .decoding import build_boundary_targets
from .experiment import sha256, write_json
from .retained_decoder_data import PARENT_SHA
from .retained_decoder_train import ARMS, PREFIXES, RetainedSpanHead, tensor_hash


RECIPE = "last_two1000_retention_v6b"
ZERO = {"purpose_kl_weight": 0., "boundary_ce_weight": 0.}
PROFILES = {"no_retention": ZERO,
            "purpose_kl": {"purpose_kl_weight": 1., "boundary_ce_weight": 0.},
            "boundary_ce": {"purpose_kl_weight": 0., "boundary_ce_weight": 1.},
            "purpose_kl_boundary_ce": {"purpose_kl_weight": 1., "boundary_ce_weight": 1.}}
TEMPERATURE = 2.
COMMON = 12
DETERMINISM = {"algorithms": True, "warn_only": False, "cublas_workspace_config": ":4096:8",
               "cudnn_deterministic": True, "cudnn_benchmark": False,
               "cuda_matmul_allow_tf32": False, "cudnn_allow_tf32": False,
               "matmul_precision": "highest", "torch_threads": 1}


def require_determinism():
    from .encoder_adaptation_train import runtime_flags
    actual = runtime_flags()
    if actual != DETERMINISM:
        raise ValueError(f"Strict deterministic runtime changed: {actual}")
    return actual


def configure_determinism():
    # Importing Torch is permitted; initializing CUDA before its workspace is not.
    if torch.cuda.is_initialized():
        raise ValueError("Require a fresh process before CUDA initialization")
    os.environ["CUBLAS_WORKSPACE_CONFIG"] = ":4096:8"
    torch.use_deterministic_algorithms(True, warn_only=False)
    torch.backends.cudnn.deterministic = True
    torch.backends.cudnn.benchmark = False
    torch.set_num_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    return require_determinism()


def digest_json(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True, ensure_ascii=False).encode()).hexdigest()


def source_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in
            ("encoder_retention.py", "encoder_retention_train.py")}


def validate_protocol(protocol):
    from .encoder_adaptation_train import RECIPE as BASE_RECIPE, validate_protocol as validate_base
    base = protocol["base_protocol"]
    if sha256(base["path"]) != base["sha256"]:
        raise ValueError("Frozen V5 base protocol changed")
    inherited = json.loads(Path(base["path"]).read_text())
    validate_base(inherited)
    if (protocol["training"]["recipe"] != RECIPE or protocol["profiles"] != PROFILES or
            protocol["purpose_retention"]["temperature"] != TEMPERATURE or
            protocol["boundary_retention"]["weights"] != [.15, 1., 1., 1., 1.] or
            protocol["full_run"]["training_wall_budget_seconds"] != 1200 or
            protocol["execution_canary"]["budget_seconds_per_arm"] != 120):
        raise ValueError("Retention constants differ from the declared V6b recipe")
    deterministic = protocol["training"]["determinism"]
    expected = {key: value for key, value in DETERMINISM.items()
                if key not in {"cuda_matmul_allow_tf32", "cudnn_allow_tf32"}}
    expected["tf32"] = False
    if (any(deterministic.get(key) != value for key, value in expected.items()) or
            protocol["full_run"]["new_models"] != 8 or protocol["full_run"]["steps_per_model"] != 1000):
        raise ValueError("Deterministic eight-model campaign contract changed")
    adapted = copy.deepcopy(protocol)
    adapted["training"]["recipe"] = BASE_RECIPE
    validate_base(adapted)
    for key in ("selection", "selection_sha256", "common_replay", *ARMS,
                "old_data", "teacher_data", "teacher_sidecar"):
        if protocol["data"][key] != inherited["data"][key]:
            raise ValueError("Retention changed the frozen V5 cohort")
    if protocol["training"]["expected_order_sha256"] != inherited["training"]["expected_order_sha256"]:
        raise ValueError("Retention changed the frozen V5 order")
    if (tuple(protocol["anchors"]) != ARMS or protocol["baseline"]["profile"] != "no_retention" or
            any(protocol["baseline"][key] != value for key, value in ZERO.items())):
        raise ValueError("Retention anchors or zero profile changed")


def validate_anchor_state(parent, checkpoint, arm, config_hash):
    """Validate actual tensors, not only a declared frozen count."""
    metadata = checkpoint.get("retained_decoder_adaptation", {})
    if (metadata.get("parent_sha256") != PARENT_SHA or metadata.get("arm") != arm or
            metadata.get("steps") != 1000 or metadata.get("config_sha256") != config_hash):
        raise ValueError("Anchor adaptation metadata differs from the fixed historical arm")
    if set(checkpoint) != set(parent) | {"retained_decoder_adaptation"}:
        raise ValueError("Anchor checkpoint structure changed")
    if any(checkpoint[name] != value for name, value in parent.items() if name != "model_state"):
        raise ValueError("Anchor model configuration or tokenizer metadata changed")
    original, actual = parent["model_state"], checkpoint["model_state"]
    if set(actual) != set(original):
        raise ValueError("Anchor tensor keys changed")
    head, frozen = {}, []
    for name, value in actual.items():
        if (value.shape != original[name].shape or value.dtype != original[name].dtype or
                value.dtype != torch.float32 or not bool(torch.isfinite(value).all())):
            raise ValueError("Anchor tensor shape/dtype/finite contract changed")
        if name.startswith(PREFIXES):
            head[name] = value
        else:
            frozen.append(name)
            if not torch.equal(value, original[name]):
                raise ValueError(f"Historical anchor changed a frozen tensor: {name}")
    if len(frozen) != 61 or len(head) != 6 or sum(x.numel() for x in head.values()) != 17163:
        raise ValueError("Anchor must contain the original 61 frozen tensors and six head tensors")
    return head


def checked_common(rows, row_hashes):
    if len(rows) != 16:
        raise ValueError("Retention requires the exact 12 common plus four auxiliary documents")
    common = rows[:COMMON]
    if (any(row["id"] not in row_hashes or digest_json(row) != row_hashes[row["id"]] for row in common) or
            any(row["id"] in row_hashes for row in rows[COMMON:])):
        raise ValueError("Retention row is missing, changed, reordered into auxiliary, or not admitted common replay")
    return common


def purpose_kl(outputs, targets, zero):
    if len(outputs) != COMMON or len(targets) != COMMON:
        raise ValueError("Purpose retention denominator must remain 12 common documents")
    losses = []
    for output, target in zip(outputs, targets, strict=True):
        if target.ndim != 2 or target.shape[1] != 7 or target.requires_grad or not bool(torch.isfinite(target).all()):
            raise ValueError("Malformed detached seven-class anchor logits")
        if output is None:
            if len(target):
                raise ValueError("Missing student logits for annotated common spans")
            losses.append(zero)
            continue
        student = output["purpose_logits"][0]
        if student.shape != target.shape or not len(target):
            raise ValueError("Student/anchor occurrence axes differ")
        teacher = F.softmax(target.to(student.device) / TEMPERATURE, dim=-1)
        losses.append(F.kl_div(F.log_softmax(student / TEMPERATURE, dim=-1), teacher,
                              reduction="none").sum(-1).mean() * TEMPERATURE ** 2)
    return torch.stack(losses).mean()


def boundary_ce(logits, metadata, rows):
    if len(rows) != COMMON or len(metadata) != COMMON or logits.shape[0] != COMMON:
        raise ValueError("Boundary retention denominator must remain 12 common documents")
    targets = build_boundary_targets(metadata, [row["spans"] for row in rows],
                                     max_bytes=logits.shape[1], device=logits.device)
    weights = torch.tensor([.15, 1., 1., 1., 1.], device=logits.device)
    elements = F.cross_entropy(logits.float().transpose(1, 2), targets, weight=weights,
                               ignore_index=-100, reduction="none")
    valid = targets != -100
    return ((elements * valid).sum(1) / valid.sum(1).clamp_min(1)).mean()


def component_gradients(loss, groups, semantic_head):
    names = list(groups)
    parameters = [p for name in names for p in groups[name]]
    gradients = torch.autograd.grad(loss, parameters, retain_graph=True, allow_unused=True)
    report, offset = {}, 0
    for name in names:
        values = gradients[offset:offset + len(groups[name])]
        offset += len(groups[name])
        if any(value is not None and not bool(torch.isfinite(value).all()) for value in values):
            raise ValueError("Nonfinite retention component gradient")
        squared = sum(float(value.detach().float().square().sum()) for value in values if value is not None)
        report[name] = {"l2": squared ** .5, "connected_tensors": sum(value is not None for value in values)}
        if name != "head" or semantic_head:
            if squared <= 0:
                raise ValueError(f"Retention component did not reach {name}")
        elif any(value is not None for value in values):
            raise ValueError("Boundary retention unexpectedly reached the semantic head")
    return report


class TrainingBudget:
    """One ledger shared across profiles; no per-profile reset of the full cap."""

    def __init__(self, path, canary, clock=time.perf_counter):
        self.path, self.canary, self.clock = path, canary, clock
        self.completed, self.started, self.active = [], None, None

    def begin(self, profile, arm):
        if self.started is not None:
            raise ValueError("A training budget interval is already active")
        self.active, self.started = {"profile": profile, "arm": arm}, self.clock()
        self.check()

    def snapshot(self):
        elapsed = 0. if self.started is None else self.clock() - self.started
        total = sum(item["training_seconds"] for item in self.completed) + elapsed
        return {"completed": self.completed, "active": self.active, "active_seconds": elapsed,
                "training_seconds": total, "execution_only_canary": self.canary,
                "limit_seconds": 120 if self.canary else 1200,
                "scope": "Per-arm training loops for canary; sum of all eight full training loops"}

    def check(self):
        record = self.snapshot()
        write_json(self.path, record)
        measured = record["active_seconds"] if self.canary else record["training_seconds"]
        if measured >= record["limit_seconds"]:
            raise TimeoutError("Shared retention campaign training budget exhausted")

    def finish(self):
        self.check()  # Includes the last in-flight optimizer update.
        self.completed.append({**self.active, "training_seconds": self.clock() - self.started})
        self.started, self.active = None, None
        write_json(self.path, self.snapshot())


class AnchorStore:
    def __init__(self, directory, expected_logits=None):
        self.directory, self.records, self.metadata, self.closure = directory, {}, {}, {}
        self.expected_logits = expected_logits

    def prepare(self, protocol, parent, model, rows, cache, inputs, span_cache_path):
        if self.records:
            self.verify()
            return
        self.directory.mkdir()
        row_hashes = {row["id"]: digest_json(row) for row in rows}
        if len(row_hashes) != 4000 or [row["id"] for row in cache] != list(row_hashes):
            raise ValueError("Anchor source/cache IDs are not the complete ordered common cohort")
        for arm in ARMS:
            spec = protocol["anchors"][arm]
            directory = Path(spec["directory"])
            path = directory / "best.pt"
            config_path = directory.parent / "config.json"
            completion_path = directory.parent / "completion.json"
            training_path = directory / "training.json"
            config = json.loads(config_path.read_text())
            complete = json.loads(completion_path.read_text())
            training = json.loads(training_path.read_text())
            if sha256(path) != spec["checkpoint_sha256"]:
                raise ValueError("Historical purpose anchor checkpoint hash changed")
            if (config["recipe"] != "strong1000" or config["steps"] != 1000 or config["execution_only_canary"] or
                    config["input_sha256"] != {key: inputs[key] for key in ("selection", "cache", "parent")} or
                    config["order_sha256"] != protocol["training"]["expected_order_sha256"] or
                    not complete["complete"] or complete["arms"][arm]["checkpoint_sha256"] != sha256(path) or
                    sha256(config["protocol"]) != config["protocol_sha256"]):
                raise ValueError("Historical anchor training/configuration provenance changed")
            checkpoint = torch.load(path, map_location="cpu", weights_only=True)
            state = validate_anchor_state(parent, checkpoint, arm, sha256(config_path))
            if (training["final_head_sha256"] != tensor_hash(state) or training["steps"] != 1000 or
                    training["frozen_tensors_unchanged"] != 61 or
                    training["order_sha256"] != config["order_sha256"]):
                raise ValueError("Historical anchor actual head differs from its training record")
            for filename, expected in parent["tokenizer_files"].items():
                if sha256(directory / filename) != expected:
                    raise ValueError("Historical anchor tokenizer bytes changed")
                self.closure[str(directory / filename)] = expected
            for bound in (path, config_path, completion_path, training_path, Path(config["protocol"])):
                self.closure[str(bound)] = sha256(bound)
            head = RetainedSpanHead(model).cpu().eval().requires_grad_(False)
            head.load_state_dict(state)
            result, probabilities = [], []
            with torch.no_grad():
                for row, record in zip(rows, cache, strict=True):
                    logits = head.purpose(head.span_hidden(record["features"].float())).detach().clone()
                    if logits.shape != (len(row["spans"]), 7) or not bool(torch.isfinite(logits).all()):
                        raise ValueError("Malformed frozen anchor target")
                    result.append({"id": row["id"], "row_sha256": row_hashes[row["id"]], "logits": logits})
                    if len(logits):
                        probabilities.append(F.softmax(logits / TEMPERATURE, -1))
            probabilities = torch.cat(probabilities)
            top = probabilities.topk(2, dim=-1).values
            payload = {"arm": arm, "temperature": TEMPERATURE, "checkpoint_sha256": sha256(path),
                       "input_sha256": inputs, "source_sha256": source_hashes(),
                       "span_cache": {"path": str(span_cache_path), "sha256": inputs["cache"]},
                       "ordered_common_rows_sha256": digest_json(list(row_hashes.items())),
                       "tokenizer_files": parent["tokenizer_files"], "rows": result}
            cache_path = self.directory / f"{arm}.pt"
            torch.save(payload, cache_path)
            self.closure[str(cache_path)] = sha256(cache_path)
            self.records[arm] = {row["id"]: row["logits"] for row in result}
            self.metadata[arm] = {"checkpoint": str(path), "checkpoint_sha256": sha256(path),
                "cache": str(cache_path), "cache_sha256": sha256(cache_path),
                "historical_config_sha256": sha256(config_path), "historical_sources": config["source_sha256"],
                "ordered_common_rows_sha256": payload["ordered_common_rows_sha256"],
                "frozen_tensors_verified": 61, "head_sha256": tensor_hash(state),
                "logits_sha256": tensor_hash(self.records[arm]), "documents": 4000, "spans": len(probabilities),
                "training_only_temperature_entropy_mean": float(-(probabilities * probabilities.clamp_min(torch.finfo(torch.float32).tiny).log()).sum(-1).mean()),
                "training_only_temperature_top_margin_mean": float((top[:, 0] - top[:, 1]).mean())}
            if self.expected_logits is not None and self.metadata[arm]["logits_sha256"] != self.expected_logits[arm]:
                raise ValueError("Rebuilt full-run anchor targets differ from the checked canary")
        write_json(self.directory / "manifest.json", {"anchors": self.metadata, "closure": self.closure,
            "span_cache": {"path": str(span_cache_path), "sha256": inputs["cache"]},
            "selection": {"path": protocol["data"]["selection"], "sha256": inputs["selection"]},
            "raw_inputs": {name: protocol["data"][name] for name in ("old_data", "teacher_data", "teacher_sidecar")}})
        self.closure[str(self.directory / "manifest.json")] = sha256(self.directory / "manifest.json")
        self.verify()

    def verify(self):
        if any(sha256(path) != expected for path, expected in self.closure.items()):
            raise ValueError("Historical anchor/cache closure changed during training")
        for arm, rows in self.records.items():
            if tensor_hash(rows) != self.metadata[arm]["logits_sha256"]:
                raise ValueError("Detached anchor logits changed in memory")


class Retention:
    """Narrow extension consumed by the unchanged default V5 training loop."""

    validate_protocol = staticmethod(validate_protocol)
    source_hashes = staticmethod(source_hashes)

    def __init__(self, profile, anchors, budget):
        self.profile, self.anchors, self.budget = profile, anchors, budget
        self.weights = ZERO if profile == "no_retention" else PROFILES[profile]
        self.active = any(self.weights.values())

    def prepare(self, args, protocol, parent, model, cohorts, cache, inputs):
        require_determinism()
        self.protocol_sha256 = inputs["protocol"]
        self.row_hashes = {row["id"]: digest_json(row) for row in cohorts["common_replay"]}
        self.anchor_metadata = {}
        if self.weights["purpose_kl_weight"]:
            self.anchors.prepare(protocol, parent, model, cohorts["common_replay"],
                                 cache["cohorts"]["common_replay"], inputs, args.cache)
            self.anchor_metadata = self.anchors.metadata

    def config_fields(self):
        return {"recipe": RECIPE, "encoder_retention": {"profile": self.profile, **self.weights,
                "temperature": TEMPERATURE, "protocol_sha256": self.protocol_sha256,
                "anchors": self.anchor_metadata, "determinism": require_determinism()},
                "feature_reference": "Student full-source features recomputed online; detached historical purpose targets may use original span cache"}

    def checkpoint_metadata(self, arm):
        anchor = self.anchor_metadata.get(arm, {})
        return {"profile": self.profile, "protocol_sha256": self.protocol_sha256, **self.weights,
                "temperature": TEMPERATURE, "anchor_checkpoint_sha256": anchor.get("checkpoint_sha256"),
                "anchor_cache_sha256": anchor.get("cache_sha256"), "determinism": require_determinism()}

    def begin_arm(self, arm):
        require_determinism()
        self.budget.begin(self.profile, arm)

    def check_budget(self):
        require_determinism()
        self.budget.check()

    def finish_arm(self):
        require_determinism()
        self.budget.finish()

    def verify(self):
        require_determinism()
        self.anchors.verify()

    def zero_step(self, task, rows):
        return {"components": {"task": float(task.detach()), "purpose_kl": 0., "boundary_ce": 0.,
                               "weighted_total": float(task.detach())}, "source_ids": [row["id"] for row in rows]}

    def loss(self, arm, task, outputs, features, batch, rows, groups, step, canary):
        common = checked_common(rows, self.row_hashes)
        if len(outputs) != 16 or features.boundary_logits.shape[0] != 16:
            raise ValueError("Live retention forward did not cover the complete batch")
        zero = task.new_zeros(())
        kl = purpose_kl(outputs[:COMMON], [self.anchors.records[arm][row["id"]] for row in common], zero) \
            if self.weights["purpose_kl_weight"] else zero
        boundary = boundary_ce(features.boundary_logits[:COMMON], batch["metadata"][:COMMON], common) \
            if self.weights["boundary_ce_weight"] else zero
        # Do not insert inactive zero additions into the V5 loss expression.
        total = task
        if self.weights["purpose_kl_weight"]:
            total = total + self.weights["purpose_kl_weight"] * kl
        if self.weights["boundary_ce_weight"]:
            total = total + self.weights["boundary_ce_weight"] * boundary
        if any(not bool(torch.isfinite(value)) for value in (task, kl, boundary, total)):
            raise ValueError("Nonfinite retention loss component")
        report = {"components": {name: float(value.detach()) for name, value in
                  (("task", task), ("purpose_kl", kl), ("boundary_ce", boundary), ("weighted_total", total))},
                  "source_ids": [row["id"] for row in rows]}
        if canary and step == 0:
            report["component_gradient_paths"] = {}
            if self.weights["purpose_kl_weight"]:
                report["component_gradient_paths"]["purpose_kl"] = component_gradients(kl, groups, True)
            if self.weights["boundary_ce_weight"]:
                report["component_gradient_paths"]["boundary_ce"] = component_gradients(boundary, groups, False)
        return total, report

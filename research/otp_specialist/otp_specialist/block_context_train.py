"""Matched local-block representation intervention, retaining shared graph heads."""
from __future__ import annotations

import argparse
import json
from pathlib import Path

import torch

from .block_context import BlockContextTokenizer, LocalBlockJointGraph
from .composed_binding_evaluate import evaluate_composed_context_corpus, evaluate_composed_graph
from .composed_binding_train import composed_objective, direct_objective
from .contextual_otp_train import PROJECT, checked, run
from .experiment import write_json
from .pretrained import EttinConfig


def load_local_initial(protocol):
    path = checked(protocol["initialization"]["path"], protocol["initialization"]["sha256"])
    saved = torch.load(path, map_location="cpu", weights_only=True)
    config = saved["model_config"]
    torch.manual_seed(protocol["seed"])
    model = LocalBlockJointGraph(EttinConfig(**config["ettin"]), rank=config["rank"], load_pretrained=False)
    model.load_state_dict(saved["model_state"], strict=True)
    if not all(torch.equal(value, saved["model_state"][key]) for key, value in model.state_dict().items()):
        raise ValueError("Block model initialization differs from the fixed shared checkpoint")
    return model.cuda(), config


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    protocol, output = PROJECT / args.protocol, PROJECT / args.output
    spec = json.loads(protocol.read_text())
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    path_arms = ("initial_block_composed", "block_composed_bottleneck")
    try:
        result = run(protocol, output, expected_name="block_context_training_v1",
                     loss_functions={"block_direct_bottleneck": direct_objective,
                                     "block_composed_bottleneck": composed_objective},
                     context_evaluators={name: evaluate_composed_context_corpus for name in path_arms},
                     graph_evaluators={name: evaluate_composed_graph for name in path_arms},
                     model_loader=load_local_initial,
                     tokenizer_transform=lambda tokenizer: BlockContextTokenizer(
                         tokenizer, max_block_tokens=spec["block_encoder"]["max_block_tokens"]),
                     extra_sources=("composed_binding.py", "composed_binding_decode.py", "composed_binding_evaluate.py",
                                    "composed_binding_train.py", "block_context.py", "block_context_train.py"))
    except Exception as error:
        if output.exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__, "message": str(error)})
        raise
    print(json.dumps({"complete": result["complete"], "completed_arms": result["completed_arms"]}), flush=True)


if __name__ == "__main__":
    main()

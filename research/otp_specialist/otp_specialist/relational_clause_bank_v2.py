"""Six-call candidate clause collection with calibrated, syntax-only JSON recovery.

No training admission or retries. Historical collectors and calibration failures
remain immutable. Full provider traces are retained even when parsing recovers.
"""
from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
from pathlib import Path

from .bedrock_render import call_json
from .experiment import sha256, write_json
from .relational_clause_bank import STATES, WRITER, WRITER_SYSTEM, judge_items, plans, validate_template
from .relational_judge_calibration import SYSTEM as JUDGE_SYSTEM


JUDGE = "us.anthropic.claude-sonnet-4-6"


def parse_outer_json(text):
    """Accept JSON or one complete outer JSON fence; never edit its payload.

    The preserved Sonnet calibration trace has real newline fence separators.
    Literal backslash-n separators, commentary and nested fences are rejected.
    """
    body = text.strip()
    if body.startswith("```"):
        lines = body.splitlines(keepends=True)
        if (len(lines) < 3 or lines[0].rstrip("\r\n") not in ("```json", "```")
                or lines[-1] != "```" or "```" in "".join(lines[1:-1])):
            raise ValueError("Expected one complete outer JSON fence")
        body = "".join(lines[1:-1])
    return json.loads(body)


def call_with_fence(client, model, system, payload, max_tokens):
    parsed, trace = call_json(client, model, system, payload, max_tokens)
    if parsed is not None:
        return parsed, trace
    raw = trace.get("response")
    if trace.get("error") == "JSONDecodeError" and raw and raw.get("stopReason") == "end_turn":
        try:
            text = "".join(block["text"] for block in raw["output"]["message"]["content"] if "text" in block)
            parsed = parse_outer_json(text)
            trace["outer_json_recovery"] = "complete outer fence removed; payload unchanged"
        except (ValueError, KeyError, TypeError) as error:
            trace["outer_json_recovery_error"] = str(error)
    return parsed, trace


def collection_plans():
    historical = plans()
    selected = [dict(historical[i]) for i in (0, 1, 4)]
    for plan in selected:
        if plan["kind"] == "event":
            plan["request"] += (
                " The STATUS MUST APPLY TO THE CODE belonging to {name}, never to the request itself."
                " {name} is already a complete noun phrase: do not prepend 'the' or another article."
                " Use grammatical singular code/value with both the single-request and each-request substitutions."
                " Do not claim the request has expired, is illustrative, or is usable."
            )
        else:
            plan["request"] += (
                " Grammatical examples of the purpose slot are 'to {action}' or 'its purpose is to {action}'."
                " Do not write 'for {action}' or inflect words inside the supplied infinitive."
                " Assignment or recording must be the only claim about the value; avoid 'use', 'ready',"
                " 'valid', 'active', 'working', 'usable', or any implication of current validity."
            )
    return selected


def writer_entries(plan, written):
    entries = []
    if plan["kind"] == "event":
        if (not isinstance(written, dict) or set(written) != {"families"}
                or not isinstance(written["families"], list) or len(written["families"]) != 2):
            raise ValueError("Writer must supply exactly two complete event families")
        for i, family in enumerate(written["families"]):
            if not isinstance(family, dict) or set(family) != set(STATES):
                raise ValueError("Event family must cover all four statuses")
            key = f"bedrock_clause_v2_{plan['id']}_{i}"
            split = "dev" if plan["id"] == "events_1" and i == 1 else "train"
            entries.extend({"id": key + "_" + state, "family": key, "split": split,
                "kind": "event", "status": state, "template": validate_template(family[state], "event")}
                for state in STATES)
    else:
        if (not isinstance(written, dict) or set(written) != {"templates"}
                or not isinstance(written["templates"], list) or len(written["templates"]) != 8):
            raise ValueError("Writer must supply exactly eight templates")
        entries = [{"id": f"bedrock_clause_v2_{plan['id']}_{i}",
                    "family": f"bedrock_clause_v2_{plan['id']}_{i}",
                    "split": "dev" if i in (3, 7) else "train", "kind": "issuance",
                    "template": validate_template(template, "issuance")}
                   for i, template in enumerate(written["templates"])]
    if len({entry["template"] for entry in entries}) != 8:
        raise ValueError("Duplicate writer clauses")
    return entries


def check_judgments(entries, judged):
    _, expected, keys_by_entry = judge_items(entries)
    if not isinstance(judged, dict) or set(judged) != {"items"} or not isinstance(judged["items"], list):
        raise ValueError("Judge schema mismatch")
    judgments = {item["id"]: {k: v for k, v in item.items() if k != "id"} for item in judged["items"]}
    if len(judgments) != len(judged["items"]) or judgments.keys() != expected.keys():
        raise ValueError("Judge coverage mismatch")
    accepted, rejected = [], []
    for entry in entries:
        keys = keys_by_entry[entry["id"]]
        if all(judgments[key] == expected[key] for key in keys):
            accepted.append(entry)
        else:
            rejected.append({"entry": entry, "judgments": {k: judgments[k] for k in keys},
                             "expected": {k: expected[k] for k in keys}})
    incomplete = {e["entry"]["family"] for e in rejected if e["entry"]["kind"] == "event"}
    return {"accepted": [e for e in accepted if e["family"] not in incomplete], "rejected": rejected,
            "incomplete_family_quarantine": [e for e in accepted if e["family"] in incomplete]}


def source_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in (
        "relational_clause_bank_v2.py", "relational_clause_bank.py", "relational_judge_calibration.py",
        "bedrock_render.py", "experiment.py")}


def collect(output, client=None, call=call_with_fence):
    output = Path(output)
    output.mkdir(parents=True, exist_ok=False)
    requests, sources = collection_plans(), source_hashes()
    write_json(output / "plan.json", {
        "writer": WRITER, "judge": JUDGE, "region": "us-east-1", "writer_system": WRITER_SYSTEM,
        "judge_system": JUDGE_SYSTEM, "requests": requests, "maximum_calls": 6,
        "maximum_writer_calls": 3, "maximum_judge_calls": 3, "writer_max_tokens": 4096,
        "judge_max_tokens": 8192, "retries": 0, "concurrency": 2, "source_sha256": sources,
        "family_split": "events_1 second family dev; issuance indices3,7 dev; all others train",
        "scope": "Synthetic candidate templates only; frozen bank is NOT admitted to training",
        "parser": "JSON or complete outer JSON fence with real newline separators only; no semantic repair"})
    plan_hash = sha256(output / "plan.json")
    for plan in requests:
        write_json(output / (plan["id"] + ".json"), {"id": plan["id"], "writer_started": False,
                   "judge_started": False, "complete": False, "accepted": []})
    if client is None:
        import boto3
        from botocore.config import Config
        client = boto3.client("bedrock-runtime", region_name="us-east-1", config=Config(
            connect_timeout=10, read_timeout=120, retries={"total_max_attempts": 1}))

    def operation(plan):
        path = output / (plan["id"] + ".json")
        record = {"id": plan["id"], "writer_started": True, "judge_started": False,
                  "complete": False, "accepted": []}
        write_json(path, record)
        try:
            written, trace = call(client, WRITER, WRITER_SYSTEM, {"request": plan["request"]}, 4096)
            record["writer"] = trace
            write_json(path, record)
            entries = writer_entries(plan, written)
            inputs, _, _ = judge_items(entries)
            record.update(entries=entries, judge_started=True, judge_inputs=inputs)
            write_json(path, record)
            judged, trace = call(client, JUDGE, JUDGE_SYSTEM, {"clauses": inputs}, 8192)
            record["judge"] = trace
            write_json(path, record)
            record.update(check_judgments(entries, judged))
        except Exception as error:
            record.update(admission_error=type(error).__name__ + ": " + str(error), accepted=[])
        record["complete"] = True
        write_json(path, record)
        print(json.dumps({"batch": plan["id"], "accepted": len(record["accepted"]),
                          "error": record.get("admission_error")}), flush=True)
        return record

    with ThreadPoolExecutor(max_workers=2) as pool:
        records = list(pool.map(operation, requests))
    unchanged = source_hashes() == sources and sha256(output / "plan.json") == plan_hash
    accepted = [entry for record in records for entry in record["accepted"]]
    bank = {"version": "bedrock-clause-bank-v2", "training_admitted": False,
            "admission": "blind model checks only; independent source review pending",
            "issuance": [e for e in accepted if e["kind"] == "issuance"],
            "events": [e for e in accepted if e["kind"] == "event"],
            "sources": {p.name: sha256(p) for p in sorted(output.glob("*.json"))}}
    write_json(output / "candidate-bank.json", bank)
    completion = {"complete": unchanged, "source_and_plan_unchanged": unchanged,
        "writer_attempted": sum(r["writer_started"] for r in records),
        "judge_attempted": sum(r["judge_started"] for r in records),
        "writer_responses": sum(bool(r.get("writer", {}).get("response")) for r in records),
        "judge_responses": sum(bool(r.get("judge", {}).get("response")) for r in records),
        "batch_errors": sum("admission_error" in r for r in records), "candidate_clauses": len(accepted),
        "training_admitted": False, "files_sha256": {p.name: sha256(p) for p in sorted(output.glob("*.json"))}}
    write_json(output / "completion.json", completion)
    if not unchanged:
        raise RuntimeError("Collection source or plan changed")
    return completion


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    print(json.dumps(collect(parser.parse_args().output)), flush=True)

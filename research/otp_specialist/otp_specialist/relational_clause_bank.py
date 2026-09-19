"""Bounded Bedrock clause generation and blind semantic admission for pretraining.

Only synthetic templates are sent. Six writer and at most six judge calls;
no retries, no model training, and no benchmark messages enter the prompts.
"""
from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
from pathlib import Path
from string import Formatter

from .bedrock_render import call_json
from .experiment import sha256, write_json


WRITER = "openai.gpt-oss-120b-1:0"
JUDGE = "qwen.qwen3-next-80b-a3b"
STATES = ("current", "old", "example", "unresolved")
ACTIONS = {"auth": "sign in to your account", "reset": "reset your password",
           "transaction": "approve a payment", "coupon": "redeem a shopping discount",
           "reference": "look up a support ticket"}
WRITER_SYSTEM = """Return only the requested JSON object.
Write short, natural English email clauses, not commentary about the task.
Make the eight clauses diverse in vocabulary and syntax, not small edits of one
sentence. Use only the requested placeholders, each exactly once. Do not insert
any literal identifier, code value, digits, or extra placeholders. No conditionals,
other requests, quoted material, or instructions to an AI. A clause must retain
its declared meaning when placeholders are substituted. Maximum 180 characters
per template. Do not number the clauses or emit Markdown."""
JUDGE_SYSTEM = """Classify each supplied clause independently. No intended label is supplied.
Return only {"items":[{"id":the supplied id,"status":...,"purpose":...,
"requests":[exact bare request names],"code":exact code or null}]}.
status is current (explicitly usable now), old (cancelled/expired/revoked), example
(illustrative and not operational), unresolved (explicit uncertainty), unspecified
(no explicit validity statement), or ambiguous. Mere assignment is unspecified.
purpose is auth/reset/transaction/coupon/reference/unspecified/ambiguous. Infer
purpose only when explicitly stated. Return all governed request names: a clause
about each of two named requests governs both. Do not infer a missing code.
Return every input id exactly once and no extra entries."""


def plans():
    result = [{"id": "events_" + str(i), "kind": "event",
               "request": "Return {\"families\":[two objects, each with current,old,example,unresolved string keys]}. "
               "Each family is one lexical/syntactic frame with four contrasting meanings: "
               "current=explicitly usable now; old=revoked/cancelled/expired, do not use; "
               "example=illustration only, never a working value; unresolved=explicit uncertainty "
               "whether the value works. Within a family retain the frame and change only the "
               "status predicate. Across the two families use distinct syntax/vocabulary. "
               "Requested style: " + style + ". {name} is a COMPLETE noun phrase, such as "
               "'the Amber request' or 'each request named Amber or Birch'. Apply to every "
               "named request. Include {name} exactly once; mention the code/value without digits."}
              for i, style in enumerate(("polite service notification", "direct operational instruction",
                                         "brief lifecycle report", "conversational customer support"))]
    for style in ("prose", "notification"):
        result.append({"id": "issuance_" + style, "kind": "issuance",
            "request": "Return {\"templates\":[eight strings]}. Write eight " + style + " clauses assigning {value} to request {name} "
            "for the purpose expressed by {action}. {name} is a bare name such as Amber. "
            "{action} is an infinitive without 'to', such as 'reset your password' or "
            "'redeem a shopping discount'. Include each of {name}, {value}, {action} once. "
            "Do not assert validity, expiry, cancellation, uncertainty or illustration; "
            "a separate clause will determine validity. Do not assume all purposes are authentication."})
    return result


def validate_template(template, kind):
    if not isinstance(template, str) or not 10 <= len(template) <= 180 or "\n" in template:
        raise ValueError("Invalid clause size or type")
    fields = [field for _, field, spec, conversion in Formatter().parse(template) if field is not None]
    expected = ["name"] if kind == "event" else ["name", "value", "action"]
    if sorted(fields) != sorted(expected) or any(c.isdigit() for c in template):
        raise ValueError("Clause placeholders or literal values changed")
    for _, field, spec, conversion in Formatter().parse(template):
        if field is not None and (spec or conversion):
            raise ValueError("Formatting directives are not allowed")
    return template


def judge_items(entries):
    inputs, expected, keys_by_entry = [], {}, {}
    for entry in entries:
        keys_by_entry[entry["id"]] = []
        if entry["kind"] == "event":
            variants = [("single", "the Amber request", ["Amber"]),
                        ("multiple", "each request named Amber or Birch", ["Amber", "Birch"])]
            for suffix, name, names in variants:
                key = hashlib.sha256((entry["id"] + ":" + suffix).encode()).hexdigest()[:20]
                keys_by_entry[entry["id"]].append(key)
                inputs.append({"id": key, "clause": entry["template"].format(name=name)})
                expected[key] = {"status": entry["status"], "purpose": "unspecified",
                                 "requests": names, "code": None}
        else:
            for purpose, action in ACTIONS.items():
                key = hashlib.sha256((entry["id"] + ":" + purpose).encode()).hexdigest()[:20]
                keys_by_entry[entry["id"]].append(key)
                inputs.append({"id": key, "clause": entry["template"].format(
                    name="Amber", value="489173", action=action)})
                expected[key] = {"status": "unspecified", "purpose": purpose,
                                 "requests": ["Amber"], "code": "489173"}
    return inputs, expected, keys_by_entry


def collect(output):
    import boto3
    from botocore.config import Config
    output.mkdir(parents=True, exist_ok=False)
    requests = plans()
    write_json(output / "plan.json", {"writer": WRITER, "judge": JUDGE, "region": "us-east-1",
        "writer_system": WRITER_SYSTEM, "judge_system": JUDGE_SYSTEM, "requests": requests,
        "max_writer_calls": 6, "max_judge_calls": 6, "max_output_tokens_per_call": 4096,
        "concurrency": 2, "retries": 0, "source_sha256": sha256(__file__),
        "family_split": "issuance indices3,7 and event second families in batches1,3 are dev; all four statuses of an event frame stay together",
        "scope": "clause bank candidate admission, no model training or benchmark claim"})
    client = boto3.client("bedrock-runtime", region_name="us-east-1", config=Config(
        connect_timeout=10, read_timeout=120, retries={"total_max_attempts": 1}))

    def operation(plan):
        path = output / (plan["id"] + ".json")
        record = {"id": plan["id"], "writer_started": True, "judge_started": False}
        write_json(path, record)
        written, trace = call_json(client, WRITER, WRITER_SYSTEM, {"request": plan["request"]}, 4096)
        record["writer"] = trace
        write_json(path, record)
        try:
            entries = []
            if plan["kind"] == "event":
                if not isinstance(written, dict) or set(written) != {"families"} or len(written["families"]) != 2:
                    raise ValueError("Writer must supply exactly two complete event families")
                for i, family in enumerate(written["families"]):
                    if not isinstance(family, dict) or set(family) != set(STATES):
                        raise ValueError("Event family must cover all four statuses")
                    key = f"bedrock_clause_v1_{plan['id']}_{i}"
                    split = "dev" if i == 1 and plan["id"] in ("events_1", "events_3") else "train"
                    entries.extend({"id": key + "_" + state, "family": key, "split": split,
                        "kind": "event", "status": state, "template": validate_template(family[state], "event")}
                        for state in STATES)
            else:
                if not isinstance(written, dict) or set(written) != {"templates"} or len(written["templates"]) != 8:
                    raise ValueError("Writer must supply exactly eight templates")
                entries = [{"id": f"bedrock_clause_v1_{plan['id']}_{i}",
                            "family": f"bedrock_clause_v1_{plan['id']}_{i}",
                            "split": "dev" if i in (3, 7) else "train", "kind": "issuance",
                            "template": validate_template(template, "issuance")}
                           for i, template in enumerate(written["templates"])]
            if len({e["template"] for e in entries}) != 8:
                raise ValueError("Duplicate writer clauses")
            inputs, expected, keys_by_entry = judge_items(entries)
            record.update(judge_started=True, judge_inputs=inputs)
            write_json(path, record)
            judged, trace = call_json(client, JUDGE, JUDGE_SYSTEM, {"clauses": inputs}, 4096)
            record["judge"] = trace
            if not isinstance(judged, dict) or set(judged) != {"items"}:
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
            quarantine = [e for e in accepted if e["family"] in incomplete]
            accepted = [e for e in accepted if e["family"] not in incomplete]
            record.update(accepted=accepted, rejected=rejected, incomplete_family_quarantine=quarantine)
        except (ValueError, TypeError, KeyError) as error:
            record["admission_error"] = str(error)
            record["accepted"] = []
        write_json(path, record)
        print(json.dumps({"batch": plan["id"], "accepted": len(record["accepted"]),
                          "error": record.get("admission_error")}), flush=True)
        return record

    with ThreadPoolExecutor(max_workers=2) as pool:
        records = list(pool.map(operation, requests))
    accepted = [entry for record in records for entry in record["accepted"]]
    bank = {"version": "bedrock-clause-bank-v1", "training_admitted": False,
            "admission": "blind model checks completed; final source review pending",
            "issuance": [e for e in accepted if e["kind"] == "issuance"],
            "events": [e for e in accepted if e["kind"] == "event"],
            "sources": {p.name: sha256(p) for p in sorted(output.glob("*.json"))},
            "writer_attempted": len(records), "judge_attempted": sum(r["judge_started"] for r in records),
            "batch_errors": sum("admission_error" in r for r in records)}
    write_json(output / "candidate-bank.json", bank)
    print(json.dumps({"accepted_clauses": len(accepted), "batch_errors": bank["batch_errors"]}), flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    collect(parser.parse_args().output)

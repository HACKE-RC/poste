"""Two-call Bedrock calibration of explicit clause semantics; no training data."""
from concurrent.futures import ThreadPoolExecutor
import argparse
from pathlib import Path

from .bedrock_render import call_json
from .experiment import write_json, sha256

MODELS = ("qwen.qwen3-next-80b-a3b", "us.anthropic.claude-sonnet-4-6")
SYSTEM = """Return JSON only: {"items":[{"id":input id,"status":...,
"purpose":...,"requests":[...],"code":...}]}.
Classify each sentence from its explicit content. status: current only if the CODE
is explicitly usable now; old if expired/revoked; example if illustrative and not
operational; unresolved if usability is explicitly uncertain; unspecified if none
is asserted. Assignment or recording alone is unspecified, not current.
purpose: auth (sign in), reset (password reset), transaction (payment approval),
coupon (shopping discount), reference (support tracking), or unspecified.
Simply mentioning a request does NOT imply reference purpose.
requests: only the literal proper-name identifiers of requests, e.g. Maple, never
an operation like 'reset your password'. Include every explicitly governed name.
code: the literal code or identifier value actually written, otherwise null.
'the code', 'provided code' and 'value' are not literal code values. Preserve the
spelling of names and codes. Return each input id exactly once, no extra fields."""

CASES = (
    ("The code listed for request Indigo is 308517; its purpose is to approve a payment.",
     "unspecified", "transaction", ["Indigo"], "308517"),
    ("For request Dahlia, 703428 is recorded for looking up a support ticket.",
     "unspecified", "reference", ["Dahlia"], "703428"),
    ("You may now use the code assigned to the Larch request.",
     "current", "unspecified", ["Larch"], None),
    ("The codes assigned to the Aspen and Rowan requests have expired.",
     "old", "unspecified", ["Aspen", "Rowan"], None),
    ("The code shown for the Violet request is an illustration and must never be used.",
     "example", "unspecified", ["Violet"], None),
    ("We cannot confirm whether the code for the Birch request is usable.",
     "unresolved", "unspecified", ["Birch"], None),
    ("Code 719642 is ready to use to reset your password for request Onyx.",
     "current", "reset", ["Onyx"], "719642"),
    ("The Cedar request has reference number 810273; this identifier is for tracking support correspondence, not authentication.",
     "unspecified", "reference", ["Cedar"], "810273"),
)


def run(output):
    import boto3
    from botocore.config import Config
    output.mkdir(parents=True, exist_ok=False)
    payload = {"clauses": [{"id": f"item_{i}", "clause": row[0]} for i, row in enumerate(CASES)]}
    expected = {f"item_{i}": dict(status=r[1], purpose=r[2], requests=r[3], code=r[4])
                for i, r in enumerate(CASES)}
    write_json(output / "plan.json", dict(models=MODELS, system=SYSTEM, payload=payload,
        expected=expected, maximum_calls=2, retries=0, max_output_tokens=2048,
        criterion="All8 exact cases with full coverage; calibration alone does not establish judge reliability.",
        source_sha256=sha256(__file__), scope="Synthetic calibration only; never train on these cases."))
    client = boto3.client("bedrock-runtime", region_name="us-east-1",
        config=Config(connect_timeout=10, read_timeout=120, retries={"total_max_attempts": 1}))

    def one(model):
        result, trace = call_json(client, model, SYSTEM, payload, 2048)
        record = dict(model=model, attempted=8, scored=0, correct=0, trace=trace)
        try:
            rows = result["items"]
            actual = {r["id"]: {k: v for k, v in r.items() if k != "id"} for r in rows}
            if len(rows) != len(actual) or actual.keys() != expected.keys():
                raise ValueError("Incomplete or duplicate judgment coverage")
            record.update(scored=8, correct=sum(actual[k] == expected[k] for k in expected), actual=actual)
        except (KeyError, TypeError, ValueError) as error:
            record["error"] = str(error)
        record["passed"] = record["scored"] == record["correct"] == 8
        write_json(output / (model.replace(":", "_") + ".json"), record)
        print({k: v for k, v in record.items() if k not in ("trace", "actual")}, flush=True)
        return record

    with ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(one, MODELS))
    write_json(output / "completion.json", dict(complete=True, results=results))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    run(parser.parse_args().output)

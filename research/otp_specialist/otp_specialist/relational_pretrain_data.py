"""Controlled named-request programs for scratch pretraining, not inbox data.

Every program has two correlated source realizations. Names and opaque values
are renamed globally; occurrence and graph IDs are unchanged. Only ``text`` is
an encoder input. All other semantic fields are supervision/evaluation targets.
No teacher, tokenizer, downloaded corpus, or historical generator is invoked.
"""
from __future__ import annotations

import hashlib
import json
import random
from collections import Counter

from .schema import eligible

VERSION = "relational-pretrain-programs-v1"
MODES = ("old_first", "current_first", "both_current", "both_old", "multi_target",
         "unbound_event", "no_event", "repeated_value")
STATES = ("current", "old", "example", "unresolved")
ACTIONS = {"auth": "sign in to your account", "reset": "reset your password",
           "transaction": "approve a payment", "coupon": "redeem a shopping discount",
           "reference": "look up a support ticket"}
NAME_POOLS = {
    "train": ("Amber", "Birch", "Cedar", "Dahlia", "Elm", "Flint", "Garnet", "Hazel",
              "Indigo", "Jade", "Kestrel", "Linden", "Maple", "Nectar", "Onyx", "Pine",
              "Quartz", "Reed", "Saffron", "Topaz", "Umber", "Violet", "Willow", "Yarrow"),
    "dev": ("Aspen", "Beryl", "Clover", "Dune", "Ember", "Fern", "Grove", "Heather",
            "Iris", "Juniper", "Kelvin", "Laurel", "Moss", "Nutmeg", "Opal", "Pearl",
            "Robin", "Slate", "Tansy", "Thyme", "Vale", "Wren", "Zinnia", "Coral"),
}
# Split-specific surface forms, rather than renamed copies of one template.
ISSUE = {
    "train": (
        "For the {name} request, the {state}code to {action} is {value}.",
        "The {name} request assigns the {state}value {value} to {action}.",
        "To {action}, the {name} request supplies the {state}code {value}.",
        "Request {name} lists {value} as its {state}code to {action}.",
    ),
    "dev": (
        "With request {name}, {value} is the {state}value provided to {action}.",
        "Attached to the {name} request is the {state}code {value}, intended to {action}.",
        "If you need to {action}, the {state}value assigned under request {name} is {value}.",
        "Under {name}, the request's {state}code for you to {action} reads {value}.",
    ),
}
DECISION = {
    "train": (
        {"current": "The code for {names} remains usable.",
         "old": "The code for {names} has been revoked.",
         "example": "The code for {names} is an illustration, not a working credential.",
         "unresolved": "We cannot confirm whether the code for {names} still works."},
        {"current": "You may still use the value associated with {names}.",
         "old": "Do not use the value associated with {names}; it was withdrawn.",
         "example": "The value associated with {names} only demonstrates the process.",
         "unresolved": "Continued usability of the value associated with {names} is unknown."},
        {"current": "The value belonging to {names} is accepted now.",
         "old": "The value belonging to {names} is no longer accepted.",
         "example": "The value belonging to {names} is a sample for demonstration only.",
         "unresolved": "It is unclear whether the value belonging to {names} is accepted."},
        {"current": "For {names}, the assigned code is valid now.",
         "old": "For {names}, the assigned code is invalid after cancellation.",
         "example": "For {names}, the assigned code is illustrative and cannot be used.",
         "unresolved": "For {names}, the assigned code's validity has not been established."},
    ),
    "dev": (
        {"current": "Approval to use the code attached to {names} is still in effect.",
         "old": "Permission to use the code attached to {names} has ended.",
         "example": "The code attached to {names} serves solely as a worked example.",
         "unresolved": "There is insufficient information to establish usability for {names}."},
        {"current": "Nothing has cancelled the code issued under {names}; it can be used.",
         "old": "The code issued under {names} was cancelled and cannot be used.",
         "example": "No real action can use the demonstration code issued under {names}.",
         "unresolved": "Whether cancellation affected the code issued under {names} is uncertain."},
        {"current": "As regards {names}, the supplied code continues to work.",
         "old": "As regards {names}, the supplied code has stopped working after revocation.",
         "example": "As regards {names}, the supplied code depicts an example rather than a usable value.",
         "unresolved": "As regards {names}, we have no confirmed validity decision."},
        {"current": "The recipient can proceed with the code assigned to {names}.",
         "old": "The recipient must discard the withdrawn code assigned to {names}.",
         "example": "The recipient is viewing a nonfunctional example code assigned to {names}.",
         "unresolved": "The recipient has no assurance that the code assigned to {names} works."},
    ),
}
INLINE_STATE = {"current": "currently usable ", "old": "revoked ",
                "example": "illustrative, nonfunctional ", "unresolved": "validity-unconfirmed "}


def digest(value):
    return hashlib.sha256(json.dumps(value, ensure_ascii=False, sort_keys=True,
                                    separators=(",", ":")).encode()).hexdigest()


def _values(rng, index):
    digits = "0123456789"
    alphabet = "٠١٢٣٤٥٦٧٨٩" if index % 5 == 1 else digits
    prefix = ("", "", "Q", "α", "a\u0301")[index % 5]
    first = prefix + "".join(rng.choice(alphabet) for _ in range(6))
    second = first
    while second == first:
        second = prefix + "".join(rng.choice(alphabet) for _ in range(6))
    return [first, second]


def _rename_values(rng, values):
    # One alphabet permutation for the whole program preserves repeated values.
    table = {}
    for alphabet in ("0123456789", "٠١٢٣٤٥٦٧٨٩"):
        shift = rng.randrange(1, len(alphabet))
        table.update({ord(char): alphabet[(i + shift) % len(alphabet)]
                      for i, char in enumerate(alphabet)})
    return {value: value.translate(table) for value in dict.fromkeys(values)}


def _statuses(mode, cycle):
    if mode == "old_first":
        return ["old", "current"]
    if mode == "current_first":
        return ["current", "old"]
    if mode in ("both_current", "both_old"):
        return [mode.removeprefix("both_")] * 2
    if mode == "multi_target":
        return [STATES[cycle % 4]] * 2
    if mode == "repeated_value":
        return [("current", "old"), ("old", "current"), ("current", "current"),
                ("old", "old")][cycle % 4]
    return ["current", "old"]


def _render(program, variant, family_index):
    renamed = variant == "renamed"
    names = program["renaming"]["requests"] if renamed else {}
    values = program["renaming"]["values"] if renamed else {}
    requests = [{**request, "name": names.get(request["name"], request["name"]),
                 "value": values.get(request["value"], request["value"])}
                for request in program["requests"]]
    subject = "Request update" if program["split"] == "train" else "Service correspondence"
    pieces, candidates, issuances, events, literals = [], [], [], [], []
    offset = len(subject) + 1

    def append(clause):
        nonlocal offset
        if pieces:
            offset += 2
        start = offset
        pieces.append(clause)
        offset += len(clause)
        return {"start": start, "end": offset, "text": clause}

    def name_literals(clause_span, aliases):
        for alias in aliases:
            start = clause_span["text"].index(alias) + clause_span["start"]
            literals.append({"start": start, "end": start + len(alias), "text": alias,
                             "kind": "request_name"})

    for i, request in enumerate(requests):
        state = INLINE_STATE[request["status"]] if program["mode"] == "no_event" else ""
        clause = ISSUE[program["split"]][family_index].format(
            name=request["name"], state=state, action=ACTIONS[request["purpose"]],
            value=request["value"])
        span = append(clause)
        key = "issuance_" + str(i)
        issuances.append({**span, "id": key, "key": key, "request_key": request["key"],
                          "purpose": request["purpose"]})
        start = span["start"] + clause.index(request["value"])
        candidate = {"occurrence_id": "occurrence_" + str(i), "key": "occurrence_" + str(i),
                     "request_key": request["key"], "start": start,
                     "end": start + len(request["value"]), "text": request["value"],
                     "purpose": request["purpose"], "status": request["status"],
                     "eligible": eligible(request["purpose"], request["status"])}
        candidates.append(candidate)
        literals.append({k: candidate[k] for k in ("start", "end", "text")} | {"kind": "value"})
        name_literals(span, [request["name"]])
    for event in program["event_program"]:
        aliases = [names.get(name, name) for name in event["names"]]
        # "each request" makes a multi-target statement distributive, not one shared code.
        referents = " and ".join("the " + name + " request" for name in aliases)
        if len(aliases) > 1:
            referents = "each request named " + " or ".join(aliases)
        clause = DECISION[program["split"]][family_index][event["status"]].format(names=referents)
        span = append(clause)
        events.append({**span, "id": event["key"], "key": event["key"],
                       "type": event["status"], "status": event["status"],
                       "target_ids": list(event["targets"]), "targets": list(event["targets"])})
        name_literals(span, aliases)
    body = "\n\n".join(pieces)
    text = subject + "\n" + body
    matrix = [[int(issue["id"] in event["targets"]) for issue in issuances]
              + [int(not event["targets"])] for event in events]
    return {"id": program["id"] + ":" + variant, "program_id": program["id"],
            "view": variant, "kind": program["mode"], "mode": program["mode"],
            "split": program["split"], "family": program["family"], "subject": subject,
            "body": body, "html": "", "text": text,
            "source_sha256": hashlib.sha256(text.encode()).hexdigest(),
            "spans": candidates, "candidates": candidates, "issuances": issuances,
            "events": events, "target_matrix": matrix, "candidate_issuance": list(range(2)),
            "expected_eligible_occurrence_ids": [c["occurrence_id"] for c in candidates if c["eligible"]],
            "candidate_annotations_complete": True, "literals": sorted(literals, key=lambda item: item["start"])}


def validate_program(program):
    """Source, graph and renaming checks; no predictions enter this validation."""
    original, renamed = program["views"]
    skeletons = []
    for view in (original, renamed):
        text = view["text"]
        if text != view["subject"] + "\n" + view["body"]:
            raise ValueError("Source fields disagree")
        for item in [*view["spans"], *view["issuances"], *view["events"], *view["literals"]]:
            if not 0 <= item["start"] < item["end"] <= len(text) or text[item["start"]:item["end"]] != item["text"]:
                raise ValueError("Annotation is not an exact source span")
        for candidate, index in zip(view["candidates"], view["candidate_issuance"], strict=True):
            containers = [i for i, issue in enumerate(view["issuances"])
                          if issue["start"] <= candidate["start"] < candidate["end"] <= issue["end"]]
            if containers != [index] or candidate["eligible"] != eligible(candidate["purpose"], candidate["status"]):
                raise ValueError("Candidate containment or eligibility differs")
        if view["spans"] != view["candidates"]:
            raise ValueError("Candidate aliases disagree")
        issue_ids = [item["id"] for item in view["issuances"]]
        if len(set(issue_ids)) != len(issue_ids):
            raise ValueError("Duplicate issuance identity")
        for event, target in zip(view["events"], view["target_matrix"], strict=True):
            if (event["targets"] != event["target_ids"] or event["type"] != event["status"]
                    or not set(event["targets"]) <= set(issue_ids)
                    or target != [int(key in event["targets"]) for key in issue_ids] + [int(not event["targets"]) ]):
                raise ValueError("Event binding or NONE target differs")
            for key in event["targets"]:
                if view["candidates"][issue_ids.index(key)]["status"] != event["status"]:
                    raise ValueError("Bound event and candidate status disagree")
        if view["expected_eligible_occurrence_ids"] != [c["occurrence_id"] for c in view["candidates"] if c["eligible"]]:
            raise ValueError("Eligible occurrence inventory differs")
        # Every injected value occurrence is labelled, including equal strings.
        for value in {candidate["text"] for candidate in view["candidates"]}:
            if text.count(value) != sum(candidate["text"] == value for candidate in view["candidates"]):
                raise ValueError("Value repeated outside the annotated occurrence inventory")
        skeleton = text
        for literal in reversed(view["literals"]):
            skeleton = skeleton[:literal["start"]] + "<" + literal["kind"] + ">" + skeleton[literal["end"]:]
        skeletons.append(skeleton)
    if skeletons[0] != skeletons[1] or original["target_matrix"] != renamed["target_matrix"]:
        raise ValueError("Renaming changed source grammar or graph")
    for left, right in zip(original["spans"], renamed["spans"], strict=True):
        if any(left[key] != right[key] for key in ("occurrence_id", "request_key", "purpose", "status", "eligible")):
            raise ValueError("Renaming changed occurrence identity or semantics")
        if program["renaming"]["values"][left["text"]] != right["text"]:
            raise ValueError("Value rename is not globally consistent")
    return True


def generate_programs(count, seed=17, split="train"):
    """Return deterministic source programs; count refers to programs, not views.

    Train/dev use disjoint name pools and authored surface families. They share
    the task grammar; dev is exploratory composition coverage, not proof of
    generalization to natural mail or unseen algorithms. Callers must enforce
    their actual tokenizer length cap without cropping these labels.
    """
    if type(count) is not int or count < 0 or type(seed) is not int or split not in NAME_POOLS:
        raise ValueError("Require nonnegative count, integer seed and train/dev split")
    result = []
    for index in range(count):
        rng = random.Random(f"{VERSION}:{split}:{seed}:{index}")
        mode, cycle = MODES[index % len(MODES)], index // len(MODES)
        # Surface style is sampled independently of the mode/status schedule.
        family_index = rng.randrange(len(ISSUE[split]))
        names = rng.sample(NAME_POOLS[split], 6)
        values = _values(rng, index)
        if mode == "repeated_value":
            values[1] = values[0]
        statuses = _statuses(mode, cycle)
        purposes = rng.choices(tuple(ACTIONS), weights=(2, 2, 2, 1, 1), k=2)
        requests = [{"key": "request_" + str(i), "name": names[i], "value": values[i],
                     "purpose": purposes[i], "status": statuses[i]} for i in range(2)]
        events = []
        if mode == "multi_target":
            events.append({"key": "event_0", "names": names[:2], "status": statuses[0],
                           "targets": ["issuance_0", "issuance_1"]})
        elif mode != "no_event":
            events = [{"key": "event_" + str(i), "names": [names[i]], "status": statuses[i],
                       "targets": ["issuance_" + str(i)]} for i in range(2)]
        if mode == "unbound_event":
            events.append({"key": "event_2", "names": [names[2]], "status": STATES[cycle % 4], "targets": []})
        rng.shuffle(events)
        program = {"version": VERSION, "id": f"relational-{split}-{seed}-{index:05d}",
                   "split": split, "family": f"relational_{split}_{family_index}",
                   "mode": mode, "requests": requests, "event_program": events,
                   "renaming": {"requests": dict(zip(names[:3], names[3:], strict=True)),
                                "values": _rename_values(rng, values)}}
        program["views"] = [_render(program, variant, family_index) for variant in ("original", "renamed")]
        validate_program(program)
        result.append(program)
    return result


def summarize_programs(programs):
    """Compact source-only inventory to persist with the trainer's input manifest."""
    family_mode, purpose_status, mode_purpose, position_purpose = (Counter() for _ in range(4))
    events = none = multi = 0
    for program in programs:
        family_mode[program["family"] + "/" + program["mode"]] += 1
        for position, request in enumerate(program["requests"]):
            purpose_status[request["purpose"] + "/" + request["status"]] += 1
            mode_purpose[program["mode"] + "/" + request["purpose"]] += 1
            position_purpose[str(position) + "/" + request["purpose"]] += 1
        events += len(program["event_program"])
        none += sum(not event["targets"] for event in program["event_program"])
        multi += sum(len(event["targets"]) > 1 for event in program["event_program"])
    views = [view for program in programs for view in program["views"]]
    return {"version": VERSION, "programs": len(programs), "views": len(views),
            "programs_sha256": digest(programs),
            "splits": dict(Counter(p["split"] for p in programs)),
            "modes": dict(Counter(p["mode"] for p in programs)),
            "families": dict(Counter(p["family"] for p in programs)),
            "family_mode": dict(family_mode), "purpose_status": dict(purpose_status),
            "mode_purpose": dict(mode_purpose), "position_purpose": dict(position_purpose),
            "events_per_original": events, "none_positive_per_original": none,
            "multi_target_per_original": multi,
            "maximum_characters": max((len(v["text"]) for v in views), default=0),
            "maximum_words": max((len(v["text"].split()) for v in views), default=0),
            "coverage_limit": "Paired views are correlated; finite authored templates share task grammar. "
                              "Purpose/status/template combinations are not a full Cartesian product; "
                              "actual tokenizer lengths and natural-email transfer are not measured here."}

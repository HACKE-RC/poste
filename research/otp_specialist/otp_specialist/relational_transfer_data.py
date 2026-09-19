"""Source-only transfer interventions and independently mixed scene surfaces.

Historical v1 programs are never modified in place. The transfer conditions
change source factors, not target labels. Graphs and their stable keys remain
supervision, never encoder inputs.
"""
from __future__ import annotations

import copy
import hashlib
import random
import string

from . import relational_pretrain_data as v1
from .schema import eligible

CONDITIONS = ("original", "values_only", "train_names_only", "dev_names_only",
              "values_train_names", "values_dev_names", "issue_wording_only",
              "event_wording_only", "subject_only")


def _value_bijection(rng, values):
    """Independent alphabet permutations; separators/combining marks retained."""
    alphabets = (string.digits, "٠١٢٣٤٥٦٧٨٩", string.ascii_lowercase,
                 string.ascii_uppercase, "αβγδεζηθ")
    for _ in range(100):
        table = {}
        for alphabet in alphabets:
            shuffled = rng.sample(list(alphabet), len(alphabet))
            # Reject rotations, including identity: this probe differs from v1's
            # fixed-offset digit renaming rather than merely choosing a new shift.
            while any(shuffled == list(alphabet[i:] + alphabet[:i]) for i in range(len(alphabet))):
                shuffled = rng.sample(list(alphabet), len(alphabet))
            table.update(zip(map(ord, alphabet), shuffled, strict=True))
        result = {value: value.translate(table) for value in dict.fromkeys(values)}
        if all(before != after for before, after in result.items()):
            return result
    raise ValueError("Could not construct a nonidentity format-preserving value bijection")


def _transform_literals(program, names, values):
    result = copy.deepcopy(program)
    for request in result["requests"]:
        request["name"] = names.get(request["name"], request["name"])
        request["value"] = values.get(request["value"], request["value"])
    for event in result["event_program"]:
        event["names"] = [names.get(name, name) for name in event["names"]]
    for kind, mapping in (("requests", names), ("values", values)):
        result["renaming"][kind] = {mapping.get(left, left): mapping.get(right, right)
                                    for left, right in program["renaming"][kind].items()}
    return result


def render_views(program, *, issue_forms, event_forms, subject,
                 separator="\n\n", bullet="", events_first=False):
    """Render explicit clause choices, recording offsets during assembly.

    Forms are selected outside this function and stay identical across the two
    renamed views. Each issuance and event may use an independent surface form.
    """
    if len(issue_forms) != len(program["requests"]) or len(event_forms) != len(program["event_program"]):
        raise ValueError("Each source clause needs exactly one chosen surface form")
    views = []
    for variant in ("original", "renamed"):
        name_map = program["renaming"]["requests"] if variant == "renamed" else {}
        value_map = program["renaming"]["values"] if variant == "renamed" else {}
        issue_clauses, event_clauses = [], []
        for i, (request, form) in enumerate(zip(program["requests"], issue_forms, strict=True)):
            name = name_map.get(request["name"], request["name"])
            value = value_map.get(request["value"], request["value"])
            state = v1.INLINE_STATE[request["status"]] if program["mode"] == "no_event" else ""
            clause = form.format(name=name, state=state, value=value, action=v1.ACTIONS[request["purpose"]])
            issue_clauses.append(("issuance", i, clause, [name], value))
        for i, (event, forms) in enumerate(zip(program["event_program"], event_forms, strict=True)):
            names = [name_map.get(name, name) for name in event["names"]]
            referents = ("the " + names[0] + " request" if len(names) == 1 else
                         "each request named " + " or ".join(names))
            clause = forms[event["status"]].format(names=referents)
            event_clauses.append(("event", i, clause, names, None))
        segments = event_clauses + issue_clauses if events_first else issue_clauses + event_clauses
        candidates, issuances, events, literals, pieces = [], [], [], [], []
        offset = len(subject) + 1
        for kind, index, clause, names, value in segments:
            if pieces:
                offset += len(separator)
            pieces.append(bullet + clause)
            offset += len(bullet)
            span = {"start": offset, "end": offset + len(clause), "text": clause}
            offset = span["end"]
            for name in names:
                start = span["start"] + clause.index(name)
                literals.append({"start": start, "end": start + len(name), "text": name, "kind": "request_name"})
            if kind == "issuance":
                request = program["requests"][index]
                key = "issuance_" + str(index)
                issuances.append({**span, "id": key, "key": key,
                                  "request_key": request["key"], "purpose": request["purpose"]})
                start = span["start"] + clause.index(value)
                candidate = {"occurrence_id": "occurrence_" + str(index), "key": "occurrence_" + str(index),
                             "request_key": request["key"], "start": start, "end": start + len(value),
                             "text": value, "purpose": request["purpose"], "status": request["status"],
                             "eligible": eligible(request["purpose"], request["status"])}
                candidates.append(candidate)
                literals.append({k: candidate[k] for k in ("start", "end", "text")} | {"kind": "value"})
            else:
                event = program["event_program"][index]
                events.append({**span, "id": event["key"], "key": event["key"],
                               "type": event["status"], "status": event["status"],
                               "target_ids": list(event["targets"]), "targets": list(event["targets"])})
        body = separator.join(pieces)
        text = subject + "\n" + body
        matrix = [[int(issue["id"] in event["targets"]) for issue in issuances]
                  + [int(not event["targets"])] for event in events]
        view = {"id": program["id"] + ":" + variant, "program_id": program["id"],
                "view": variant, "kind": program["mode"], "mode": program["mode"],
                "split": program["split"], "family": program["family"], "subject": subject,
                "body": body, "html": "", "text": text,
                "source_sha256": hashlib.sha256(text.encode()).hexdigest(),
                "spans": candidates, "candidates": candidates, "issuances": issuances,
                "events": events, "target_matrix": matrix,
                "candidate_issuance": list(range(len(candidates))),
                "expected_eligible_occurrence_ids": [c["occurrence_id"] for c in candidates if c["eligible"]],
                "candidate_annotations_complete": True,
                "literals": sorted(literals, key=lambda item: item["start"])}
        views.append(view)
    return views


def generate_transfer_programs(programs, seed=29):
    """Nine matched conditions, retaining both original and renamed sources."""
    if any(program["version"] != v1.VERSION or program["split"] != "train" for program in programs):
        raise ValueError("Transfer diagnosis accepts frozen v1 training programs only")
    result = {condition: [] for condition in CONDITIONS}
    for program in programs:
        family = int(program["family"].rsplit("_", 1)[1])
        all_names = list(dict.fromkeys([*program["renaming"]["requests"], *program["renaming"]["requests"].values()]))
        all_values = list(dict.fromkeys([*program["renaming"]["values"], *program["renaming"]["values"].values()]))
        value_map = _value_bijection(random.Random(f"transfer-values:{seed}:{program['id']}"), all_values)
        name_maps = {}
        for pool in ("train", "dev"):
            available = [name for name in v1.NAME_POOLS[pool] if name not in all_names]
            fresh = random.Random(f"transfer-names:{pool}:{seed}:{program['id']}").sample(available, len(all_names))
            name_maps[pool] = dict(zip(all_names, fresh, strict=True))
        for condition in CONDITIONS:
            if condition == "original":
                result[condition].append(copy.deepcopy(program))
                continue
            names = (name_maps["dev"] if "dev_names" in condition else
                     name_maps["train"] if "train_names" in condition else {})
            values = value_map if "values" in condition else {}
            changed = _transform_literals(program, names, values)
            changed["origin_program_id"] = program["id"]
            changed["id"] = program["id"] + ":transfer:" + condition
            issue_split = "dev" if condition == "issue_wording_only" else "train"
            event_split = "dev" if condition == "event_wording_only" else "train"
            changed["views"] = render_views(
                changed, issue_forms=[v1.ISSUE[issue_split][family]] * len(changed["requests"]),
                event_forms=[v1.DECISION[event_split][family]] * len(changed["event_program"]),
                subject="Service correspondence" if condition == "subject_only" else "Request update")
            v1.validate_program(changed)
            result[condition].append(changed)
    return result


def _fresh_values(rng, values):
    """Resample each literal, preserving format but not digit-pattern fingerprints."""
    alphabets = (string.digits, "٠١٢٣٤٥٦٧٨٩", string.ascii_lowercase,
                 string.ascii_uppercase, "αβγδεζηθ")
    mapping = {}
    for value in dict.fromkeys(values):
        for _ in range(100):
            fresh = "".join(rng.choice(next(alphabet for alphabet in alphabets if char in alphabet))
                            if any(char in alphabet for alphabet in alphabets) else char
                            for char in value)
            if (fresh != value and all(fresh not in other and other not in fresh
                                       for other in mapping.values())):
                mapping[value] = fresh
                break
        else:
            raise ValueError("Could not draw distinct fresh literals with unchanged formats")
    return mapping


def _replace_view_literals(view, name_map, value_map):
    replacements = [(item, (name_map if item["kind"] == "request_name" else value_map).get(item["text"], item["text"]))
                    for item in view["literals"]]
    pieces, cursor = [], 0
    for item, replacement in replacements:
        if item["start"] < cursor or view["text"][item["start"]:item["end"]] != item["text"]:
            raise ValueError("Literal inventory overlaps or differs from the source")
        pieces.extend((view["text"][cursor:item["start"]], replacement))
        cursor = item["end"]
    pieces.append(view["text"][cursor:])
    text = "".join(pieces)

    def position(value):
        change = 0
        for item, replacement in replacements:
            if item["end"] <= value:
                change += len(replacement) - len(item["text"])
            elif item["start"] < value < item["end"] and len(replacement) != len(item["text"]):
                raise ValueError("Annotation endpoint lies inside a resized literal")
        return value + change

    result = copy.deepcopy(view)
    for field in ("spans", "issuances", "events", "literals"):
        result[field] = []
        for item in view[field]:
            start, end = position(item["start"]), position(item["end"])
            result[field].append({**item, "start": start, "end": end, "text": text[start:end]})
    result["candidates"] = result["spans"]
    result["text"] = text
    result["subject"], result["body"] = text.split("\n", 1)
    result["source_sha256"] = hashlib.sha256(text.encode()).hexdigest()
    return result


def refresh_program_literals(program, seed, rename_names=False):
    """Fresh values for one exposure, preserving labels, source wording and IDs.

    The seed must be shared across matched training arms. Each distinct old
    literal gets one fresh literal across both views and every repetition;
    original/renamed correspondence therefore remains bijective. Independent
    character draws avoid retaining a value's repeated-digit pattern.
    """
    rng = random.Random(f"literal-refresh:{seed}:{program['id']}")
    values = [*program["renaming"]["values"], *program["renaming"]["values"].values()]
    value_map = _fresh_values(rng, values)
    name_map = {}
    if rename_names:
        names = list(dict.fromkeys([*program["renaming"]["requests"], *program["renaming"]["requests"].values()]))
        available = [name for name in v1.NAME_POOLS[program["split"]] if name not in names]
        name_map = dict(zip(names, rng.sample(available, len(names)), strict=True))
    result = _transform_literals(program, name_map, value_map)
    result["views"] = [_replace_view_literals(view, name_map, value_map) for view in program["views"]]
    v1.validate_program(result)
    return result


def fresh_exposure_programs(programs, step, seed=17):
    """Refresh a selected batch; never include an arm identity in this seed."""
    if type(step) is not int or step < 0 or type(seed) is not int:
        raise ValueError("Require a nonnegative step and integer seed")
    return [refresh_program_literals(program, f"{seed}:{step}") for program in programs]

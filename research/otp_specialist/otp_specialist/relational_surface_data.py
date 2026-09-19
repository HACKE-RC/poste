"""Fresh relational scenes with counterfactual closure and distinct transfer axes.

``root_count`` means latent roots: each emits two semantic states, each with two
renamed views. These four sources are correlated. A caller must check actual
token lengths and reject an overlength root as a unit, never crop its targets.
"""
from __future__ import annotations

import copy
import random
import string
from collections import Counter

from . import relational_pretrain_data as v1
from .relational_transfer_data import _fresh_values, refresh_program_literals, render_views

VERSION = "relational-surface-programs-v2"
HELD_ROLE_PAIRS = frozenset({("auth", "reference"), ("reset", "transaction")})
SPLITS = ("train", "held_composition", "held_wording")
LAYOUTS = (("\n\n", ""), ("\n", ""), (" ", ""), ("\n", "• "))


def builtin_clause_bank():
    """Fallback smoke bank: existing authored clauses, now independently crossed.

    This is not newly collected natural language. An admitted external bank can
    replace it using the same explicit schema without changing latent programs.
    """
    issuance, events = [], []
    for split in ("train", "dev"):
        for i, template in enumerate(v1.ISSUE[split]):
            issuance.append({"id": f"builtin-{split}-issue-{i}",
                             "family": f"builtin-{split}-issue-family-{i}",
                             "split": split, "template": template.replace("{state}", "")})
        for i, forms in enumerate(v1.DECISION[split]):
            for status, template in forms.items():
                events.append({"id": f"builtin-{split}-event-{i}-{status}",
                               "family": f"builtin-{split}-event-family-{i}", "split": split,
                               "status": status, "template": template.replace("{names}", "{name}")})
    return {"issuance": issuance, "events": events,
            "metadata": {"origin": "authored v1 smoke clauses; no external review or natural-language diversity claim"}}


def validate_clause_bank(bank):
    ids, families = set(), {}
    for kind, fields in (("issuance", {"name", "value", "action"}), ("events", {"name"})):
        for entry in bank[kind]:
            if (not isinstance(entry.get("id"), str) or not entry["id"] or entry["id"] in ids
                    or not isinstance(entry.get("family"), str) or not entry["family"]
                    or entry.get("split") not in ("train", "dev")):
                raise ValueError("Clause IDs must be unique and families must have a declared train/dev split")
            ids.add(entry["id"])
            if families.setdefault(entry["family"], entry["split"]) != entry["split"]:
                raise ValueError("A clause family crosses splits")
            template = entry["template"]
            parsed = list(string.Formatter().parse(template))
            found = [name for _, name, _, _ in parsed if name is not None]
            if (set(found) != fields or len(found) != len(fields)
                    or any(spec or conversion for _, _, spec, conversion in parsed)):
                raise ValueError("Clause placeholders must appear exactly once with no formatting directives")
            if kind == "events" and entry.get("status") not in v1.STATES:
                raise ValueError("Unknown event status")
    for split in ("train", "dev"):
        if not any(entry["split"] == split for entry in bank["issuance"]):
            raise ValueError("Each lexical split needs issuance clauses")
        grouped = {}
        for entry in bank["events"]:
            if entry["split"] == split:
                group = grouped.setdefault(entry["family"], {})
                if entry["status"] in group:
                    raise ValueError("A family needs exactly one clause per status")
                group[entry["status"]] = entry
        if not grouped or any(set(group) != set(v1.STATES) for group in grouped.values()):
            raise ValueError("Incomplete event family: quarantine upstream, do not invent missing status clauses")
    return True


def role_pair(program):
    return tuple(sorted(request["purpose"] for request in program["requests"]))


def primitive_inventory(programs):
    issuance, events, event_families, names, purposes, layouts = set(), set(), set(), set(), set(), set()
    for program in programs:
        surface = program["surface"]
        issuance.update(surface["issuance_ids"])
        events.update(surface["event_ids"])
        event_families.update(surface["event_families"])
        names.update(program["renaming"]["requests"])
        names.update(program["renaming"]["requests"].values())
        purposes.update(request["purpose"] for request in program["requests"])
        layouts.add(surface["layout"])
    return {"issuance_ids": sorted(issuance), "event_ids": sorted(events),
            "event_families": sorted(event_families), "names": sorted(names),
            "purposes": sorted(purposes), "layouts": sorted(layouts),
            "modes": sorted({program["mode"] for program in programs})}


def _counterfactual(base, index):
    changed = copy.deepcopy(base)
    changed["id"] = base["root_program_id"] + ":counterfactual"
    states = [request["status"] for request in base["requests"]]
    if states[0] != states[1]:
        for i, request in enumerate(changed["requests"]):
            request["status"] = states[1 - i]
        for event in changed["event_program"]:
            if event["targets"]:
                target = 1 - int(event["targets"][0].rsplit("_", 1)[1])
                event["targets"] = [f"issuance_{target}"]
                event["names"] = [changed["requests"][target]["name"]]
        changed["counterfactual_kind"] = "inline_status_swap" if base["mode"] == "no_event" else "event_target_swap"
    else:
        target = (index // 16) % 2
        replacement = v1.STATES[v1.STATES.index(states[target]) ^ 1]
        changed["requests"][target]["status"] = replacement
        if base["mode"] == "multi_target":
            changed["event_program"] = [
                {"key": f"event_{i}", "names": [request["name"]], "status": request["status"],
                 "targets": [f"issuance_{i}"]} for i, request in enumerate(changed["requests"])]
            changed["counterfactual_kind"] = "split_shared_event_local_status"
        else:
            for event in changed["event_program"]:
                if event["targets"] == [f"issuance_{target}"]:
                    event["status"] = replacement
            changed["counterfactual_kind"] = "inline_local_status" if base["mode"] == "no_event" else "local_event_status"
    if role_pair(base) != role_pair(changed):
        raise ValueError("A counterfactual crossed the role-pair split")
    return changed


def generate_fresh_programs(root_count, seed=17, split="train", clause_bank=None,
                            training_programs=None):
    """Return 2*root_count programs, each containing two exact renamed views.

    held_composition reserves unordered purpose pairs auth/reference and
    reset/transaction. It uses only clause primitives actually seen in the
    supplied training programs. held_wording uses disjoint clause families but
    training role-pair support and the same request-name/action vocabulary.
    Neither split claims unseen-algorithm generalization.
    """
    if type(root_count) is not int or root_count < 0 or type(seed) is not int or split not in SPLITS:
        raise ValueError("Require a nonnegative root count, integer seed and explicit generalization split")
    bank = copy.deepcopy(clause_bank if clause_bank is not None else builtin_clause_bank())
    validate_clause_bank(bank)
    if split == "held_composition" and not training_programs:
        raise ValueError("Held composition requires the actual training primitive inventory")
    if training_programs and any(program.get("generalization_split") != "train" for program in training_programs):
        raise ValueError("Primitive coverage may come only from this generator's training programs")
    seen = primitive_inventory(training_programs) if training_programs else None
    lexical_split = "dev" if split == "held_wording" else "train"
    issues = [entry for entry in bank["issuance"] if entry["split"] == lexical_split]
    event_groups = {}
    for entry in bank["events"]:
        if entry["split"] == lexical_split:
            event_groups.setdefault(entry["family"], {})[entry["status"]] = entry
    if split == "held_composition":
        issues = [entry for entry in issues if entry["id"] in seen["issuance_ids"]]
        event_groups = {family: entries for family, entries in event_groups.items()
                        if all(entry["id"] in seen["event_ids"] for entry in entries.values())}
        if not issues or not event_groups:
            raise ValueError("Insufficient actual training coverage for a seen-clause composition test")
    names_pool = list(v1.NAME_POOLS["train"])
    if seen:
        names_pool = [name for name in names_pool if name in seen["names"]]
        if len(names_pool) < 6:
            raise ValueError("Insufficient observed names to isolate the requested shift")
    roots, bank_hash = [], v1.digest(bank)
    status_pairs = [(left, right) for left in v1.STATES for right in v1.STATES]
    for index in range(root_count):
        rng = random.Random(f"{VERSION}:{seed}:{split}:{index}")
        states = status_pairs[index % len(status_pairs)]
        for _ in range(1000):
            purposes = [rng.choice(tuple(v1.ACTIONS)) for _ in range(2)]
            held = tuple(sorted(purposes)) in HELD_ROLE_PAIRS
            if held == (split == "held_composition"):
                break
        else:
            raise ValueError("Could not sample the registered role-pair partition within the bound")
        if seen and not set(purposes) <= set(seen["purposes"]):
            raise ValueError("A supposedly seen role has no actual training occurrence")
        mode = rng.choice(("separate", "unbound_event", "no_event", "repeated_value"))
        if states[0] == states[1] and (index // 16 + index % 4) % 2 == 0:
            mode = "multi_target"
        if split == "held_composition" and mode not in seen["modes"]:
            raise ValueError("A supposedly seen topology has no actual training occurrence")
        names = rng.sample(names_pool, 6)
        values = v1._values(rng, index)
        if mode == "repeated_value":
            values[1] = values[0]
        root_id = f"relational-surface-{split}-{seed}-{index:06d}"
        requests = [{"key": f"request_{i}", "name": names[i], "value": values[i],
                     "purpose": purposes[i], "status": states[i]} for i in range(2)]
        events = []
        if mode == "multi_target":
            events = [{"key": "event_0", "names": names[:2], "status": states[0],
                       "targets": ["issuance_0", "issuance_1"]}]
        elif mode != "no_event":
            events = [{"key": f"event_{i}", "names": [names[i]], "status": states[i],
                       "targets": [f"issuance_{i}"]} for i in range(2)]
        if mode == "unbound_event":
            events.append({"key": "event_2", "names": [names[2]],
                           "status": v1.STATES[index % 4], "targets": []})
        rng.shuffle(events)
        base = {"version": VERSION, "id": root_id + ":base", "root_program_id": root_id,
                "split": "train" if split == "train" else "dev", "generalization_split": split,
                "family": f"relational_surface_{split}", "mode": mode,
                "requests": requests, "event_program": events, "counterfactual_kind": "base",
                "renaming": {"requests": dict(zip(names[:3], names[3:], strict=True)),
                             "values": _fresh_values(rng, values)}}
        counter = _counterfactual(base, index)
        selected_issues = [rng.choice(issues) for _ in requests]
        if mode == "no_event":
            selected_issues = []
            for position in range(2):
                required_states = {program["requests"][position]["status"] for program in (base, counter)}
                inline_ids = [i for i in range(len(v1.ISSUE[lexical_split]))
                              if split != "held_composition" or all(
                                  f"inline-{lexical_split}-{i}-{status}" in seen["issuance_ids"]
                                  for status in required_states)]
                if not inline_ids:
                    raise ValueError("No observed no-event issuance/status primitive for held composition")
                i = rng.choice(inline_ids)
                selected_issues.append({"id": f"inline-{lexical_split}-{i}",
                                        "template": v1.ISSUE[lexical_split][i]})
        selected_events = [rng.choice(list(event_groups.values())) for _ in events]
        layout = rng.choice(seen["layouts"] if seen and split == "held_composition" else range(len(LAYOUTS)))
        events_first = bool(rng.getrandbits(1))
        for program in (base, counter):
            choices = selected_events
            if program["counterfactual_kind"] == "split_shared_event_local_status":
                choices = selected_events * 2
            # The frozen renderer accepts {names}; bank {name} is a complete
            # noun phrase. Convert the placeholder, never the rendered wording.
            forms = [{status: entry["template"].replace("{name}", "{names}")
                      for status, entry in family.items()} for family in choices]
            program["views"] = render_views(program,
                issue_forms=[entry["template"] for entry in selected_issues], event_forms=forms,
                subject="Request update", separator=LAYOUTS[layout][0], bullet=LAYOUTS[layout][1],
                events_first=events_first)
            program["surface"] = {"bank_sha256": bank_hash, "bank_metadata": bank.get("metadata", {}),
                "issuance_ids": [entry["id"] + ("-" + request["status"] if mode == "no_event" else "")
                                 for entry, request in zip(selected_issues, program["requests"], strict=True)],
                "event_ids": [family[event["status"]]["id"] for family, event in zip(choices, program["event_program"], strict=True)],
                "event_families": [next(iter(family.values()))["family"] for family in choices],
                "layout": layout, "events_first": events_first}
            v1.validate_program(program)
            roots.append(program)
    return roots


def refresh_counterfactual_exposure(programs, step, seed=17):
    """Fresh per-exposure values shared by BOTH semantic states of each root.

    The older v1 refresh seeds each program separately. That is appropriate for
    v1, but would break value identity across these new counterfactual states.
    A batch here must therefore contain complete two-state roots.
    """
    counts = Counter(program["root_program_id"] for program in programs)
    if type(step) is not int or step < 0 or type(seed) is not int or any(count != 2 for count in counts.values()):
        raise ValueError("Require a valid exposure seed/step and complete two-state roots")
    by_root = {}
    result = []
    for program in programs:
        root = program["root_program_id"]
        prior = by_root.setdefault(root, program["renaming"])
        if prior != program["renaming"]:
            raise ValueError("Counterfactual states disagree about literal correspondence")
        seeded = {**program, "id": root}
        refreshed = refresh_program_literals(seeded, f"{seed}:{step}")
        refreshed["id"] = program["id"]
        result.append(refreshed)
    return result


def summarize_corpus(programs):
    summary = v1.summarize_programs(programs)
    summary["version"] = VERSION
    summary["latent_roots"] = len({program["root_program_id"] for program in programs})
    summary["generalization_splits"] = dict(Counter(program["generalization_split"] for program in programs))
    summary["counterfactuals"] = dict(Counter(program["counterfactual_kind"] for program in programs))
    summary["role_pairs"] = dict(Counter("/".join(role_pair(program)) for program in programs))
    summary["primitives"] = primitive_inventory(programs)
    summary["status_by_position"] = dict(Counter(f"{position}/{request['status']}" for program in programs
                                                   for position, request in enumerate(program["requests"])))
    summary["composition_scope"] = "Reserved unordered purpose pairs only; not unseen algorithms. Actual clause/name/role coverage is reported."
    return summary

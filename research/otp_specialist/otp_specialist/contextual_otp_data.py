"""Controlled context-first code curriculum; labels never depend on code shape.

Reuses the existing source renderer and canonical graph validator. Every group
contains three purpose conditions x two status states x two renamed views, plus
two explicitly code-free prose rows. Only text is an inference input.
"""
from __future__ import annotations

import copy
import hashlib
import random
import string
from collections import Counter

from . import relational_pretrain_data as v1
from .joint_graph_data import source_graph
from .relational_surface_data import HELD_ROLE_PAIRS, LAYOUTS, generate_fresh_programs, role_pair
from .relational_transfer_data import render_views

VERSION = "contextual-otp-programs-v1"
SHAPES = ("digits4", "digits6", "digits8", "mixed_alnum", "upper_letters", "mixed_letters", "common_word")
SECURITY = frozenset(("auth", "reset", "transaction"))
WORD_POOLS = {
    "train": ("BASIL", "LANTERN", "MARBLE", "COPPER", "VELVET", "HARBOR", "ACORN", "PEBBLE"),
    "held_wording": ("NIMBUS", "POPLAR", "ORCHID", "CANYON", "WALNUT", "SUNDIAL", "THISTLE", "OSPREY"),
}


def _partition(value):
    return hashlib.sha256(value.encode()).digest()[0] % 2


def _draw_value(rng, shape, split, forbidden, used):
    """Disjoint random-value spaces and common-word pools; no label access."""
    for _ in range(10000):
        if shape.startswith("digits"):
            value = ''.join(rng.choices(string.digits, k=int(shape[6:])))
        elif shape == "common_word":
            value = rng.choice(WORD_POOLS[split])
        else:
            alphabet = string.ascii_uppercase if shape == "upper_letters" else string.ascii_letters
            if shape == "mixed_alnum":
                chars = [rng.choice(string.ascii_lowercase), rng.choice(string.ascii_uppercase), rng.choice(string.digits)]
                chars += rng.choices(string.ascii_letters + string.digits, k=rng.choice((3, 5)))
            elif shape == "mixed_letters":
                chars = [rng.choice(string.ascii_lowercase), rng.choice(string.ascii_uppercase)]
                chars += rng.choices(alphabet, k=rng.choice((4, 6)))
            else:
                chars = rng.choices(alphabet, k=rng.choice((6, 8)))
            rng.shuffle(chars)
            value = ''.join(chars)
        if shape != "common_word":
            if _partition(value) != int(split == "held_wording") or value in sum(WORD_POOLS.values(), ()):
                continue
        if value.lower() in forbidden.lower() or any(value in other or other in value for other in used):
            continue
        return value
    raise ValueError("Could not draw collision-free code literals within the fixed bound")


def _recipe(program):
    split = "dev" if program["generalization_split"] == "held_wording" else "train"
    issue_forms = []
    for identifier in program["surface"]["issuance_ids"]:
        index = int(identifier.split('-')[2] if identifier.startswith("inline-") else identifier.rsplit('-', 1)[1])
        form = v1.ISSUE[split][index]
        issue_forms.append(form if program["mode"] == "no_event" else form.replace("{state}", ""))
    event_forms = [v1.DECISION[split][int(family.rsplit('-', 1)[1])]
                   for family in program["surface"]["event_families"]]
    separator, bullet = LAYOUTS[program["surface"]["layout"]]
    return {"issue_forms": issue_forms, "event_forms": event_forms, "subject": "Request update",
            "separator": separator, "bullet": bullet, "events_first": program["surface"]["events_first"]}


def _annotate(program):
    program["views"] = render_views(program, **program["context_render"])
    for view in program["views"]:
        view.update({key: program[key] for key in
                     ("context_group_id", "role_condition", "semantic_state", "role_edited_request_index", "value_shapes")})
        view["paired_baseline_id"] = f"{program['context_group_id']}:original:{program['semantic_state']}:{view['view']}"
        source_graph(view)
    v1.validate_program(program)


def _prose(group, split):
    rows = []
    for view in group["programs"][0]["views"]:
        values = list(dict.fromkeys(span["text"] for span in view["spans"]))
        words = ' and '.join(values)
        # These are written words in an ordinary exercise, not issued values,
        # request aliases, demonstrations of credentials or validity decisions.
        if split == "train":
            body = f"The handwriting exercise contains {words}. The class compared the letter shapes and spacing on the page."
            subject = "Handwriting practice"
        else:
            body = f"On their practice sheets, students wrote {words}. They examined the handwriting and the distance between characters."
            subject = "Writing workshop"
        text = subject + '\n' + body
        row = {"id": f"{group['id']}:prose:{view['view']}", "program_id": None,
               "context_group_id": group["id"], "role_condition": "prose_only",
               "semantic_state": "prose_only", "view": view["view"], "split": "train" if split == "train" else "dev",
               "family": f"authored_handwriting_negative_{split}", "kind": "no_event", "mode": "no_event",
               "subject": subject, "body": body, "html": "", "text": text,
               "source_sha256": hashlib.sha256(text.encode()).hexdigest(),
               "spans": [], "candidates": [], "issuances": [], "events": [], "literals": [],
               "target_matrix": [], "candidate_issuance": [], "expected_eligible_occurrence_ids": [],
               "candidate_annotations_complete": True, "matched_literals": values,
               "paired_code_row_id": view["id"]}
        source_graph(row)
        rows.append(row)
    return rows


def _refresh_group(group, step, seed):
    group = copy.deepcopy(group)
    programs = group["programs"]
    split = group["split"]
    root = group["id"]
    base = programs[0]
    rng = random.Random(f"{VERSION}:values:{seed}:{step}:{root}")
    shape_rng = random.Random(f"{VERSION}:shapes:{seed}:{step}:{root}")
    repeated = base["mode"] == "repeated_value"
    forbidden = str([p["context_render"] for p in programs]) + str(base["renaming"]["requests"]) + str(v1.ACTIONS)
    used, original, renamed, shapes = [], [], [], []
    for i in range(2):
        if i and repeated:
            original.append(original[0]); renamed.append(renamed[0]); shapes.append(shapes[0])
            continue
        shape = shape_rng.choice(SHAPES)
        shapes.append(shape)
        for target in (original, renamed):
            value = _draw_value(rng, shape, split, forbidden, used)
            target.append(value)
            used.append(value)
    for program in programs:
        for request, value in zip(program["requests"], original, strict=True):
            request["value"] = value
        program["renaming"]["values"] = dict(zip(original, renamed, strict=True))
        program["value_shapes"] = list(shapes)
        _annotate(program)
    group["standalone_rows"] = _prose(group, split)
    group["rows"] = [v for p in programs for v in p["views"]] + group["standalone_rows"]
    group["exposure"] = {"step": step, "seed": seed}
    validate_group(group)
    return group


def validate_group(group):
    """Check role-only edits, full status/view closure, and exact graph identity."""
    programs = group["programs"]
    by_key = {(p["role_condition"], p["semantic_state"]): p for p in programs}
    expected = {(role, state) for role in ("original", "role_0", "role_1") for state in ("base", "counterfactual")}
    if len(programs) != 6 or set(by_key) != expected:
        raise ValueError("Require all six contextual programs")
    for program in programs:
        v1.validate_program(program)
        if role_pair(program) in HELD_ROLE_PAIRS:
            raise ValueError("Contextual role edit crosses reserved purpose pairs")
        baseline = by_key["original", program["semantic_state"]]
        target = program["role_edited_request_index"]
        for i, (left, right) in enumerate(zip(baseline["requests"], program["requests"], strict=True)):
            if any(left[k] != right[k] for k in ("key", "name", "value", "status")):
                raise ValueError("Purpose intervention changed identity, literal or validity")
            if i == target:
                if (left["purpose"] in SECURITY) == (right["purpose"] in SECURITY):
                    raise ValueError("Purpose edit must cross the security-purpose boundary")
            elif left["purpose"] != right["purpose"]:
                raise ValueError("Purpose edit changed an unrelated request")
        if baseline["event_program"] != program["event_program"] or baseline["renaming"] != program["renaming"]:
            raise ValueError("Role edit changed event graph or renaming")
        for left, right in zip(baseline["views"], program["views"], strict=True):
            lg, rg = source_graph(left), source_graph(right)
            if lg["edges"] != rg["edges"] or [x["status"] for x in lg["evidence"]] != [x["status"] for x in rg["evidence"]]:
                raise ValueError("Role edit changed link graph or evidence labels")
    if len(group["standalone_rows"]) != 2 or any(source_graph(r)["codes"] for r in group["standalone_rows"]):
        raise ValueError("Require two complete code-free source rows")
    return True


def _assemble(groups):
    programs = [p for g in groups for p in g["programs"]]
    rows = [r for g in groups for r in g["rows"]]
    stats = Counter()
    for row in rows:
        stats[f"actions/{len(row['expected_eligible_occurrence_ids'])}"] += 1
        for c in row["spans"]:
            stats[f"purpose/{c['purpose']}"] += 1
            stats[f"status/{c['status']}"] += 1
    flips, paired = Counter(), Counter()
    for group in groups:
        by_id = {row["id"]: row for row in group["rows"]}
        for p in group["programs"]:
            for i, shape in enumerate(p["value_shapes"]):
                stats[f"shape/{shape}"] += 2
            if p["role_edited_request_index"] is not None:
                for row in p["views"]:
                    i = p["role_edited_request_index"]
                    left, right = by_id[row["paired_baseline_id"]]["spans"][i], row["spans"][i]
                    paired[left["status"]] += 1
                    flips[left["status"]] += left["eligible"] != right["eligible"]
    return {"version": VERSION, "program_groups": groups, "programs": programs,
            "standalone_rows": [r for g in groups for r in g["standalone_rows"]], "rows": rows,
            "summary": {"latent_groups": len(groups), "programs": len(programs),
                        "program_views": len(programs)*2, "standalone_rows": len(groups)*2, "rows": len(rows),
                        "counts": dict(stats), "same_literal_role_pairs_by_status": dict(paired),
                        "eligibility_changing_role_pairs_by_status": dict(flips),
                        "modes": dict(Counter(p["mode"] for p in programs)),
                        "graph_validated": True},
            "metadata": {"shape_policy": "Seven equiprobable choices from an independent RNG per distinct literal; repeated occurrences share shape/value.",
                         "split_policy": "Reserved purpose pairs excluded in every role condition; held_wording uses dev clause families/dev aliases and disjoint values.",
                         "random_value_partition": "SHA256(value)[0] modulo 2: train=0, held_wording=1; common words use disjoint explicit pools.",
                         "language_scope": "Existing four authored clause families per split; one authored prose-negative family. Not broad natural-language coverage.",
                         "only_inference_input": "text", "model_calls": 0}}


def generate_context_corpus(root_count=256, seed=211, *, split="train"):
    """Generate complete 14-view groups without accessing any benchmark files."""
    if split not in WORD_POOLS or type(root_count) is not int or root_count < 0 or type(seed) is not int:
        raise ValueError("Require nonnegative root_count, integer seed, train or held_wording")
    bases = generate_fresh_programs(root_count, seed, split)
    groups = []
    for index in range(root_count):
        pair = copy.deepcopy(bases[index*2:index*2+2])
        root = f"contextual-otp-{split}-{seed}-{index:06d}"
        if split == "held_wording":
            old_names = list(dict.fromkeys([*pair[0]["renaming"]["requests"], *pair[0]["renaming"]["requests"].values()]))
            fresh = random.Random(f"{VERSION}:names:{seed}:{index}").sample(v1.NAME_POOLS["dev"], len(old_names))
            mapping = dict(zip(old_names, fresh, strict=True))
            for p in pair:
                for r in p["requests"]: r["name"] = mapping[r["name"]]
                for e in p["event_program"]: e["names"] = [mapping[n] for n in e["names"]]
                p["renaming"]["requests"] = {mapping[a]: mapping[b] for a,b in p["renaming"]["requests"].items()}
        rng = random.Random(f"{VERSION}:roles:{seed}:{index}")
        alternatives = []
        for i in range(2):
            old, other = pair[0]["requests"][i]["purpose"], pair[0]["requests"][1-i]["purpose"]
            allowed = [p for p in v1.ACTIONS if (p in SECURITY) != (old in SECURITY) and tuple(sorted((p,other))) not in HELD_ROLE_PAIRS]
            alternatives.append(rng.choice(allowed))
        programs = []
        for role, target in (("original", None), ("role_0", 0), ("role_1", 1)):
            for state, before in zip(("base", "counterfactual"), pair, strict=True):
                p = copy.deepcopy(before)
                p.update(id=f"{root}:{role}:{state}", root_program_id=f"{root}:{role}", context_group_id=root,
                         role_condition=role, semantic_state=state, role_edited_request_index=target,
                         context_render=_recipe(before), version=VERSION)
                if target is not None: p["requests"][target]["purpose"] = alternatives[target]
                programs.append(p)
        group = {"id": root, "split": split, "programs": programs, "program_ids": [p["id"] for p in programs]}
        groups.append(_refresh_group(group, 0, seed))
    return _assemble(groups)


def refresh_context_exposure(program_groups, step, seed=211):
    """Freshly sample all literals/shapes, preserving whole paired-context groups."""
    if type(step) is not int or step < 0 or type(seed) is not int:
        raise ValueError("Require nonnegative exposure step and integer seed")
    if len({g["id"] for g in program_groups}) != len(program_groups):
        raise ValueError("Duplicate contextual group")
    return _assemble([_refresh_group(g, step, seed) for g in program_groups])

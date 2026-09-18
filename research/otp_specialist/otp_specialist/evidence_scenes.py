"""Small controlled whole-message evidence canary; no public benchmark text.

Every injected opaque value is annotated before normalization. Four views share
one latent scene, and source phrase families stay in a single split. Repeated
grammar and filler are intentional controls, not independent language coverage.
"""

from __future__ import annotations

import argparse
from collections import Counter
from dataclasses import dataclass, replace
import hashlib
import json
from pathlib import Path
import random
import re
import string

from .data import CommandNormalizer
from .schema import DatasetAudit, eligible, semantic_tags, validate_row
from .tokenization import ByteBPETokenizer

VERSION = "whole-message-evidence-v3-canary-2"
VIEWS = ("base", "value_rename", "status_flip", "irrelevant_append")
STATES = ("current", "old", "example", "unresolved")


@dataclass(frozen=True)
class Family:
    name: str
    issue: str
    current: str
    old: str
    example: str
    unresolved: str


# These are authored phrase families, not digit variants. Their shared slot
# grammar still induces correlation and is recorded in the corpus manifest.
TRAIN_FAMILIES = (
    Family("finish", "For {name}, enter {code} to {action}.", "You can still use the value for {name}.", "The value for {name} has been withdrawn.", "The value for {name} appears here only to illustrate the process.", "We cannot tell whether the value for {name} is still accepted."),
    Family("prepared", "We prepared {code} so you can {action} for {name}.", "The value for {name} remains ready to use.", "We have canceled the value for {name} since sending it.", "Treat the value for {name} as a sample from the training guide.", "Acceptance of the value for {name} has not been confirmed."),
    Family("continue", "To {action}, continue with {code}; this concerns {name}.", "Continue with the value for {name} as instructed.", "Do not continue with the value for {name}; it was replaced.", "The value for {name} is part of a walkthrough, rather than an issued value.", "The system has not reported whether the value for {name} was replaced."),
    Family("ready", "Your next step for {name} is to {action} using {code}.", "That next step for {name} is available now.", "That next step for {name} was closed and its value is obsolete.", "That next step for {name} is a demonstration with a made-up value.", "The next step for {name} may have been closed; we are awaiting confirmation."),
    Family("supply", "Supply {code} when you {action} for {name}.", "The supplied value for {name} is the one currently expected.", "The supplied value for {name} is no longer expected after the change.", "The supplied value for {name} is printed as an instructional example.", "It is unclear which value is currently expected for {name}."),
    Family("issued", "A value has been issued for {name}: {code}. Use it to {action}.", "The issuance for {name} remains in effect.", "The issuance for {name} has been revoked.", "The issuance for {name} is fictional text in a demonstration.", "The issuance record for {name} does not establish whether it remains in effect."),
    Family("waiting", "The screen for {name} is waiting for {code} so you can {action}.", "The screen for {name} still expects that value.", "The screen for {name} has moved on and rejects that value.", "The screen for {name} is shown only as an example in these instructions.", "We have not checked whether the screen for {name} still expects that value."),
    Family("paste", "Paste {code} into the field for {name} to {action}.", "The field for {name} accepts the supplied value now.", "The field for {name} no longer accepts the supplied value.", "The field for {name} and its contents are a mockup.", "Whether the field for {name} accepts the supplied value is unknown."),
    Family("requested", "You asked to {action} for {name}; the requested value is {code}.", "The requested value for {name} is still available for that step.", "The requested value for {name} was retired when the request changed.", "The requested value for {name} belongs to a practice exercise.", "The request history for {name} is incomplete, so its value may no longer work."),
    Family("complete", "Complete {name} with {code} when you {action}.", "Completion of {name} can proceed with that value.", "Completion of {name} with that value has been disabled.", "Completion of {name} is described using a demonstration value.", "We are unsure whether completion of {name} can proceed with that value."),
    Family("provide", "When prompted for {name}, provide {code} to {action}.", "The prompt for {name} still accepts the provided value.", "The prompt for {name} now rejects the provided value as outdated.", "The prompt for {name} is reproduced from an example page.", "We cannot verify whether the prompt for {name} still accepts the provided value."),
    Family("assigned", "We assigned {code} to {name} so that you can {action}.", "The assignment for {name} is still in place.", "The assignment for {name} has been removed.", "The assignment for {name} is a simulated entry for instruction.", "The assignment record for {name} has not yet been reconciled."),
    Family("keep", "Keep {code} at hand for {name}; you will use it to {action}.", "The value kept for {name} is still the required one.", "Discard the value kept for {name}; it has expired.", "The value kept for {name} is a specimen shown for reference.", "We do not know whether the value kept for {name} has expired."),
    Family("respond", "For {name}, respond with {code} when you want to {action}.", "A response using the value for {name} can be submitted now.", "A response using the value for {name} will now be rejected.", "The response value for {name} is included solely as an example.", "We cannot promise that a response using the value for {name} will be accepted."),
    Family("confirm", "To {action} as part of {name}, the field needs {code}.", "The field associated with {name} is ready for that value.", "The field associated with {name} was reset and that value is invalid.", "The field associated with {name} is a training illustration.", "The field associated with {name} may have been reset since this was sent."),
    Family("available", "Here is {code} for {name}, which lets you {action}.", "The supplied value for {name} is available for immediate use.", "The supplied value for {name} is unavailable because the request ended.", "The supplied value for {name} was invented for this tutorial.", "The request for {name} may have ended; the supplied value has not been checked."),
    Family("use_field", "Use {code} in the field associated with {name} to {action}.", "There has been no change to the required value for {name}.", "A change to {name} made the previously supplied value unusable.", "The required value for {name} is represented by a dummy in this guide.", "We have conflicting reports about whether the required value for {name} changed."),
    Family("next_screen", "The next screen for {name} asks for {code} before you {action}.", "That screen for {name} remains open to the supplied value.", "That screen for {name} has timed out, invalidating the supplied value.", "That screen for {name} is part of a sample flow with a sample value.", "We cannot determine whether that screen for {name} has timed out."),
    Family("copied", "The value to copy for {name} is {code}; use it to {action}.", "The copyable value for {name} remains usable.", "The copyable value for {name} has been superseded and must not be used.", "The copyable value for {name} is copied from an illustrative exercise.", "We do not have enough information to determine if the copyable value for {name} was superseded."),
    Family("supplied", "We have supplied {code} for {name} so you may {action}.", "Our supplied value for {name} is still effective.", "Our supplied value for {name} ceased to be effective after the update.", "Our supplied value for {name} is an example chosen for the manual.", "Our records disagree about whether the supplied value for {name} is effective."),
    Family("request_field", "The field tied to {name} requires {code} to {action}.", "The requirement for {name} is unchanged; the value can be used.", "The requirement for {name} changed; the value is no longer usable.", "The requirement for {name} is shown with a fabricated sample value.", "We cannot establish whether the requirement for {name} has changed."),
    Family("carry", "Carry {code} over to {name} when you {action}.", "The value carried over for {name} is accepted at present.", "The value carried over for {name} was deactivated.", "The value carried over for {name} is used only in an example scenario.", "We have no confirmation that the value carried over for {name} is accepted."),
    Family("enter_here", "For {name}, the value you need to {action} is {code}.", "The needed value for {name} has not been withdrawn.", "The needed value for {name} was withdrawn after generation.", "The needed value for {name} is hypothetical in this description.", "Whether the needed value for {name} was withdrawn is not recorded."),
    Family("attached_step", "The step attached to {name} uses {code} to {action}.", "That step for {name} remains enabled with the same value.", "That step for {name} was disabled, and its value cannot be used.", "That step for {name} is a rehearsal using a pretend value.", "The enabled state of the step for {name} cannot be established."),
    Family("take", "Take {code} to the screen for {name} and use it to {action}.", "The screen connected to {name} continues to accept that value.", "The screen connected to {name} stopped accepting that value.", "The screen connected to {name} is a practice screen, with a practice value.", "We cannot say whether the screen connected to {name} still accepts that value."),
    Family("lookup", "We looked up {code} for {name}; it is the value used to {action}.", "The looked-up value for {name} is still in force.", "The looked-up value for {name} has since lapsed.", "The looked-up value for {name} is from a worked example.", "We cannot establish whether the looked-up value for {name} has lapsed."),
    Family("responding", "In response to {name}, we are sending {code} so you can {action}.", "The response for {name} still contains the usable value.", "The value in the response for {name} was canceled afterward.", "The response for {name} is reproduced as an illustrative message.", "The response history for {name} leaves the value's usability unresolved."),
    Family("pass_along", "For {name}, {code} is the value to pass into the form to {action}.", "The form for {name} will accept the value as supplied.", "The form for {name} will reject the value because it was retired.", "The form for {name} appears in a tutorial using dummy data.", "We are awaiting a decision on whether the form for {name} accepts that value."),
    Family("entry", "The entry for {name} reads {code}; this is how you {action}.", "The entry for {name} is still the operative entry.", "The entry for {name} is obsolete following the replacement.", "The entry for {name} is an illustrative record, not an issuance.", "We cannot identify whether the entry for {name} remains operative."),
    Family("brought", "We brought up {code} for {name} so you can {action}.", "The value brought up for {name} is still usable.", "The value brought up for {name} became unusable when the request closed.", "The value brought up for {name} is a demonstration specimen.", "It is not clear whether the request for {name} closed after the value was brought up."),
    Family("final_field", "Before you {action} for {name}, fill the field with {code}.", "The field for completing {name} retains the same expected value.", "The field for completing {name} has discarded the earlier value.", "The field for completing {name} is being illustrated with a sample value.", "We cannot tell which value the field for completing {name} expects now."),
    Family("message", "This message supplies {code} for {name}, allowing you to {action}.", "The value supplied in this message for {name} is still accepted.", "The value supplied in this message for {name} was revoked later.", "The message for {name} is sample correspondence for a demonstration.", "Later correspondence may have revoked the value for {name}, but we cannot confirm it."),
)

DEV_FAMILIES = (
    Family("retrieve", "Retrieve {code} from this note when you need to {action} for {name}.", "The retrieved value for {name} works at this point.", "The retrieved value for {name} was rescinded.", "The retrieved value for {name} is a placeholder in a worked scenario.", "We lack the information needed to judge whether the retrieved value for {name} works."),
    Family("resume", "Resume {name} with {code} to {action}.", "The value for resuming {name} is currently recognized.", "The value for resuming {name} is no longer recognized.", "Resuming {name} is being demonstrated with fictional data.", "We cannot ascertain whether the value for resuming {name} is recognized."),
    Family("route", "Route {code} into the requested field for {name} when you {action}.", "The routed value for {name} has remained usable.", "The routed value for {name} lost its validity when the request was abandoned.", "The routed value for {name} is displayed as sample material.", "The status of the routed value for {name} has not been established."),
    Family("obtain", "For {name}, {code} is what you should enter to {action}.", "What was provided for {name} remains suitable for use.", "What was provided for {name} is now invalid following revocation.", "What was provided for {name} was fabricated to explain the procedure.", "Whether what was provided for {name} remains suitable is still being investigated."),
    Family("screen_reply", "Reply on the screen with {code} for {name} to {action}.", "The reply value for {name} remains recognized by the screen.", "The reply value for {name} is rejected after cancellation.", "The reply value for {name} belongs to a fictitious demonstration.", "We have not established whether the reply value for {name} is recognized by the screen."),
    Family("finish_request", "To {action} and finish {name}, the requested input is {code}.", "The requested input for finishing {name} still applies.", "The requested input for finishing {name} no longer applies.", "Finishing {name} is being explained with a nonfunctional sample input.", "It is uncertain whether the requested input for finishing {name} still applies."),
    Family("designated", "We designated {code} for {name}; enter it when you {action}.", "The designated value for {name} is recognized as usable.", "The designated value for {name} was annulled.", "The designated value for {name} serves only as an illustration.", "Recognition of the designated value for {name} is uncertain."),
    Family("readback", "The value read back for {name} is {code}, which you use to {action}.", "The read-back value for {name} remains accepted.", "The read-back value for {name} was invalidated by a later change.", "The read-back value for {name} comes from a demonstration transcript.", "We cannot verify continued acceptance of the read-back value for {name}."),
)

ACTIONS = {
    "auth": ("finish signing in", "confirm that it is you", "verify access to your account"),
    "reset": ("reset your forgotten password", "restore access by choosing a new password", "complete password recovery"),
    "transaction": ("authorize the bank transfer", "approve this card payment", "confirm the outgoing payment"),
    "coupon": ("redeem the discount", "claim the promotional price", "apply the shopping offer"),
    "reference": ("identify the order in a support inquiry", "look up the delivery record", "quote the invoice reference"),
    "other": ("label the warehouse container", "identify the manufacturing batch", "locate the equipment asset"),
    "unresolved": ("continue with the requested process", "finish the unspecified step", "complete the next part"),
}
FILLER = (
    "Our help pages describe the menus and explain where the navigation links appear. The layout can differ between compact and expanded views.",
    "You may change the display language in the preferences panel. The selection affects explanatory text and menu labels throughout the interface.",
    "The support team groups questions by subject so that the appropriate specialist can review them. A description of the screen is often useful.",
    "Keyboard navigation is available throughout the interface. The focus outline follows the selected control as you move between sections.",
    "The accessibility page describes contrast options and text sizing. These preferences help readers choose a comfortable presentation.",
    "The contact page lists the usual support channels. Responses are handled in the language selected for the conversation when staff are available.",
    "Page headers provide a short description of the section beneath them. Related help topics are listed near the end of each page.",
    "You can switch between compact and comfortable spacing from the display menu. The content remains the same whichever presentation you choose.",
    "A printed copy may use different margins from the screen view. Long paragraphs wrap according to the available page width.",
    "The application follows the device preference for light or dark backgrounds. You can also choose a presentation manually in the appearance panel.",
    "Feedback about confusing labels is welcome. Describing the task you were trying to accomplish helps the documentation team improve the wording.",
    "The help index collects common topics in alphabetical order. A short description accompanies each heading to make browsing easier.",
)
APPENDIX = "For reading comfort, the appearance menu also offers wider paragraph spacing and a choice of background shades."
MODES = ("single", "mixed", "old_new", "picker", "no_code", "other_target_refuted", "repeat", "single",
         "single", "single", "mixed", "single", "no_code", "single", "single", "single")


@dataclass(frozen=True)
class Candidate:
    key: str
    value: str
    purpose: str
    status: str
    name: str
    action: str


@dataclass(frozen=True)
class Scene:
    id: str
    family: Family
    split: str
    candidates: tuple[Candidate, ...]
    mode: str
    long: bool
    subject_style: int
    filler: tuple[str, ...] = ()


def make_value(rng: random.Random, index: int) -> str:
    alphabet = string.ascii_letters + string.digits
    formats = ((string.digits, 6, ""), (alphabet, 4, ""), (alphabet, 12, ""),
               (alphabet, 8, "-"), (alphabet, 6, " "), ("٠١٢٣٤٥٦٧٨٩", 6, ""),
               ("αβγδεζηθABCDabcd23456789", 8, ""))
    chars, count, separator = formats[index % len(formats)]
    value = "".join(rng.choice(chars) for _ in range(count))
    if separator == "-":
        return value[:4] + "-" + value[4:]
    if separator == " ":
        return " ".join(value[x:x + 2] for x in range(0, count, 2))
    return value


def rename_value(value: str) -> str:
    alphabets = (string.ascii_lowercase, string.ascii_uppercase, string.digits, "٠١٢٣٤٥٦٧٨٩", "αβγδεζηθ")
    translation = {char: alphabet[(index + 3) % len(alphabet)] for alphabet in alphabets for index, char in enumerate(alphabet)}
    return "".join(translation.get(char, char) for char in value)


def latent_scene(split: str, index: int, seed: int) -> Scene:
    families = TRAIN_FAMILIES if split == "train" else DEV_FAMILIES
    family_index = index % len(families)
    cycle = index // len(families)
    family = families[family_index]
    rng = random.Random(f"{seed}:{split}:{index}")
    status = STATES[(cycle // len(MODES) + family_index) % len(STATES)]
    mode = MODES[cycle % len(MODES)]
    purpose = rng.choice(tuple(ACTIONS))
    if mode in ("mixed", "old_new", "picker", "other_target_refuted", "repeat"):
        purpose = rng.choice(("auth", "reset", "transaction"))
    if mode == "no_code":
        purpose = rng.choice(("coupon", "reference", "other"))
    if mode in ("picker", "other_target_refuted"):
        status = "current"
    if mode == "old_new":
        status = "old"
    first = Candidate("primary", make_value(rng, index), purpose, status, "your earlier request", rng.choice(ACTIONS[purpose]))
    candidates = [first]
    if mode in ("mixed", "old_new", "picker", "other_target_refuted"):
        second_purpose = rng.choice(("coupon", "reference")) if mode == "mixed" else purpose
        second_state = "old" if mode == "other_target_refuted" else "current"
        second_value = make_value(rng, index + 2)
        while second_value == first.value:
            second_value = make_value(rng, index + 2)
        candidates.append(Candidate("secondary", second_value, second_purpose, second_state, "your later request", rng.choice(ACTIONS[second_purpose])))
    if mode == "repeat":
        candidates.append(replace(first, key="primary_repeat"))
    return Scene(f"evidence-v3-{split}-{index:05d}", family, split, tuple(candidates), mode,
                 (cycle + family_index) % 2 == 0, rng.randrange(3))


def view_candidates(scene: Scene, view: str):
    candidates = list(scene.candidates)
    if view == "value_rename":
        candidates = [replace(candidate, value=rename_value(candidate.value)) for candidate in candidates]
    if view == "status_flip":
        state = STATES[(STATES.index(candidates[0].status) + 1) % len(STATES)]
        candidates = [replace(candidate, status=state) if candidate.name == candidates[0].name else candidate for candidate in candidates]
    return candidates


def map_exact(text: str, value: str, *, occurrence: int = 0):
    matches = list(re.finditer(re.escape(value), text))
    if occurrence >= len(matches):
        raise ValueError("annotation did not survive actual normalization")
    start, end = matches[occurrence].span()
    return {"start": start, "end": end, "text": value}


def render_scene(scene: Scene, view: str, normalize):
    candidates = view_candidates(scene, view)
    issues = [scene.family.issue.format(name=candidate.name, code=candidate.value, action=candidate.action) for candidate in candidates]
    # Repeat the same issuance sentence deliberately; occurrence mapping below
    # preserves both intervals while status evidence refers to the shared value.
    notes = {candidate.name: getattr(scene.family, candidate.status).format(name=candidate.name) for candidate in candidates}
    beginning = list(issues)
    subject = ""
    if scene.subject_style == 1:
        subject = "A note about the request you made"
    elif scene.subject_style == 2:
        subject = beginning.pop(0)
    body_parts = beginning + list(scene.filler) + list(notes.values())
    if view == "irrelevant_append":
        body_parts.append(APPENDIX)
    body = "\n\n".join(body_parts)
    text = normalize(subject, body, "")
    spans, evidence, keys = [], [], []
    value_occurrences: Counter[str] = Counter()
    issue_occurrences: Counter[str] = Counter()
    for candidate, issue in zip(candidates, issues, strict=True):
        code_span = map_exact(text, candidate.value, occurrence=value_occurrences[candidate.value])
        value_occurrences[candidate.value] += 1
        issue_span = map_exact(text, issue, occurrence=issue_occurrences[issue])
        issue_occurrences[issue] += 1
        note = notes[candidate.name]
        if text.count(note) != 1:
            raise ValueError("decision evidence must survive normalization exactly once")
        note_span = map_exact(text, note)
        spans.append({**code_span, "purpose": candidate.purpose, "status": candidate.status,
                      "eligible": eligible(candidate.purpose, candidate.status)})
        entry = {**code_span, "support": [issue_span], "contradiction": [], "uncertainty": []}
        slot = "support" if candidate.status == "current" else "uncertainty" if candidate.status == "unresolved" else "contradiction"
        entry[slot].append(note_span)
        evidence.append(entry)
        keys.append(candidate.key)
    for value, count in value_occurrences.items():
        if len(list(re.finditer(re.escape(value), text))) != count:
            raise ValueError("opaque value collided with unrelated prose")
    if [span["start"] for span in spans] != sorted(span["start"] for span in spans):
        raise ValueError("normalization changed candidate occurrence order")
    row_id = scene.id + ":" + view
    row = {"id": row_id, "scene_id": scene.id, "family": f"evidence_{scene.split}_{scene.family.name}",
           "split": scene.split, "variant": view, "subject": subject, "body": body, "html": "", "text": text,
           "spans": spans, "tags": ["evidence_canary_v3", f"scene_mode:{scene.mode}",
               "distance:distant" if scene.filler else "distance:adjacent", *semantic_tags(spans)]}
    sidecar = {"id": row_id, "evidence": evidence, "pair_id": scene.id, "intervention": view,
               "candidate_annotations_complete": True, "candidate_keys": keys}
    validate_row(row)
    validate_evidence(row, sidecar)
    return row, sidecar


def validate_evidence(row, sidecar):
    if sidecar["id"] != row["id"] or len(sidecar["evidence"]) != len(row["spans"]) or len(sidecar["candidate_keys"]) != len(row["spans"]):
        raise ValueError("evidence does not align with candidate occurrences")
    if len(set(sidecar["candidate_keys"])) != len(sidecar["candidate_keys"]):
        raise ValueError("candidate occurrence keys must be unique")
    for candidate, evidence in zip(row["spans"], sidecar["evidence"], strict=True):
        if any(candidate[key] != evidence[key] for key in ("start", "end", "text")):
            raise ValueError("evidence candidate coordinates differ")
        for slot in ("support", "contradiction", "uncertainty"):
            for quote in evidence[slot]:
                start, end = quote["start"], quote["end"]
                if not 0 <= start < end <= len(row["text"]) or row["text"][start:end] != quote["text"]:
                    raise ValueError("evidence quotation is not exact source text")


def add_filler(scene: Scene, normalize, tokenizer: ByteBPETokenizer) -> Scene:
    if not scene.long:
        return scene
    paragraphs = []
    rng = random.Random(scene.id + ":filler")
    for _ in range(40):
        row, _ = render_scene(replace(scene, filler=tuple(paragraphs)), "base", normalize)
        count = len(tokenizer.tokenizer.encode(row["text"]).ids)
        if count >= 900:
            if count > 1150:
                raise ValueError("long scene exceeded the canary token budget")
            return replace(scene, filler=tuple(paragraphs))
        paragraphs.append(rng.choice(FILLER))
    raise ValueError("unable to construct a true long-context scene")


def write_jsonl(path: Path, rows):
    raw = b"".join((json.dumps(row, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n").encode() for row in rows)
    path.write_bytes(raw)
    return {"sha256": hashlib.sha256(raw).hexdigest(), "rows": len(rows), "bytes": len(raw)}


def generate(output: Path, *, normalizer: str, tokenizer_path: Path, train_scenes: int = 1000, dev_scenes: int = 100, seed: int = 17):
    if train_scenes < 1 or dev_scenes < 1:
        raise ValueError("scene counts must be positive")
    if output.exists() and any(output.iterdir()):
        raise ValueError("use a fresh directory; previous canaries must be preserved")
    output.mkdir(parents=True, exist_ok=True)
    tokenizer = ByteBPETokenizer.load(tokenizer_path)
    audit = DatasetAudit()
    files, lengths, gaps, distributions = {}, {}, {}, {}
    with CommandNormalizer(normalizer) as normalize:
        for split, count in (("train", train_scenes), ("dev", dev_scenes)):
            rows, sidecars, token_counts, evidence_gaps = [], [], [], []
            for index in range(count):
                scene = add_filler(latent_scene(split, index, seed), normalize, tokenizer)
                for view in VIEWS:
                    row, sidecar = render_scene(scene, view, normalize)
                    audit.add(row)
                    tokens = len(tokenizer.tokenizer.encode(row["text"]).ids)
                    if scene.filler and not 768 <= tokens <= 1200:
                        raise ValueError("distant view escaped the declared token range")
                    if scene.filler:
                        for entry in sidecar["evidence"]:
                            note = (entry["contradiction"] or entry["uncertainty"] or entry["support"][1:])[0]
                            gap = len(tokenizer.tokenizer.encode(row["text"][entry["end"]:note["start"]]).ids)
                            if gap < 512:
                                raise ValueError("distant decision evidence can still fit the local encoder window")
                            evidence_gaps.append(gap)
                    rows.append(row); sidecars.append(sidecar); token_counts.append(tokens)
            files[split] = write_jsonl(output / f"{split}.jsonl", rows)
            files[split + "_evidence"] = write_jsonl(output / f"{split}.evidence.jsonl", sidecars)
            lengths[split] = {"min": min(token_counts), "max": max(token_counts), "long_rows": sum(x >= 768 for x in token_counts), "total_tokens": sum(token_counts)}
            gaps[split] = {"min": min(evidence_gaps) if evidence_gaps else None, "max": max(evidence_gaps) if evidence_gaps else None, "candidate_occurrences": len(evidence_gaps)}
            distributions[split] = {
                "base_modes": dict(Counter(next(tag.split(":", 1)[1] for tag in row["tags"] if tag.startswith("scene_mode:")) for row in rows if row["variant"] == "base")),
                "span_purposes": dict(Counter(span["purpose"] for row in rows for span in row["spans"])),
                "span_statuses": dict(Counter(span["status"] for row in rows for span in row["spans"])),
                "eligible_value_counts": dict(Counter(len({span["text"] for span in row["spans"] if span["eligible"]}) for row in rows)),
            }
        # Mechanism pairs reuse dev phrase families; they are development controls,
        # not a new independent test. Neither view enters training.
        mechanism_rows, mechanism_evidence = [], []
        for index in range(40):
            scene = replace(latent_scene("dev", index + 10000, seed), id=f"evidence-v3-mechanism-{index:03d}", long=True)
            distant = add_filler(scene, normalize, tokenizer)
            for name, selected in (("adjacent", replace(scene, long=False)), ("distant", distant)):
                row, sidecar = render_scene(selected, name, normalize)
                mechanism_rows.append(row); mechanism_evidence.append(sidecar)
        files["mechanism"] = write_jsonl(output / "mechanism.jsonl", mechanism_rows)
        files["mechanism_evidence"] = write_jsonl(output / "mechanism.evidence.jsonl", mechanism_evidence)
        normalizer_metadata = normalize.metadata()
    manifest = {"generator": VERSION, "seed": seed, "train_base_scenes": train_scenes, "dev_base_scenes": dev_scenes,
                "declared_phrase_families": {"train": len(TRAIN_FAMILIES), "dev": len(DEV_FAMILIES)},
                "views": VIEWS, "files": files, "audit": audit.summary(), "token_lengths": lengths, "decision_evidence_token_gaps": gaps,
                "distributions": distributions,
                "tokenizer_sha256": hashlib.sha256(tokenizer_path.read_bytes()).hexdigest(), "normalizer": normalizer_metadata,
                "generator_sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
                "annotation": "Latent full-message status and purpose, source-exact occurrence and evidence annotations; no cropped-window gold invention. No human annotation.",
                "candidate_completeness": "Every deliberately injected opaque value is annotated; filler has no numbers or opaque identifiers. This is a controlled synthetic contract, not exhaustive natural-language entity annotation.",
                "correlation": "Four views share each scene; fixed slot grammar, action vocabulary and filler induce correlations across authored families. Counts do not establish independent linguistic coverage.",
                "balance": "All statuses and purposes deliberately covered, not exactly uniform: required picker and old/new scenarios increase current/old occurrence frequency. Consult per-split counts.",
                "version_note": "Canary revision2 reorders the mode schedule so the100-base dev set includes repeated values and every other declared mode; earlier provisional artifacts are preserved and were not supplied for training.",
                "exposure": "New authoring only; no public evaluation input, natural development fixture, frozen challenge or private mail used.",
                "mechanism": "40 adjacent/distant pairs using development families, excluded from training; not an independent final benchmark."}
    (output / "manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n")
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--normalizer", required=True)
    parser.add_argument("--tokenizer", type=Path, required=True)
    parser.add_argument("--train-scenes", type=int, default=1000)
    parser.add_argument("--dev-scenes", type=int, default=100)
    parser.add_argument("--seed", type=int, default=17)
    args = parser.parse_args()
    manifest = generate(args.output, normalizer=args.normalizer, tokenizer_path=args.tokenizer,
                        train_scenes=args.train_scenes, dev_scenes=args.dev_scenes, seed=args.seed)
    print(json.dumps({"files": manifest["files"], "token_lengths": manifest["token_lengths"], "decision_evidence_token_gaps": manifest["decision_evidence_token_gaps"]}, sort_keys=True))


if __name__ == "__main__":
    main()

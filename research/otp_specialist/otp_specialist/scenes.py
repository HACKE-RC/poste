"""Manually authored synthetic phrasing families with explicit slot semantics.

These families share an author, generator, role vocabulary, and renderer. They
are a controlled learning diagnostic, not independent samples of real email.
"""

from __future__ import annotations

from dataclasses import dataclass, replace
import html as html_lib
import random
from typing import Iterator, Mapping

from .schema import SPLITS

GENERATOR_VERSION = "manual-scenes-v1"
VARIANTS = ("base", "value_substitution", "role_flip", "html")
FORMATS = ("zero_numeric", "numeric", "alpha", "mixed", "hyphenated", "spaced", "arabic_indic", "fullwidth")


@dataclass(frozen=True)
class Family:
    id: str
    split: str
    subject: str
    body: str


# Each pair is authored separately. No digit variant of any family crosses a
# split. The shared slot vocabulary is intentionally not claimed to be held out.
_PHRASINGS = (
    ("Your requested {role}", "To {action}, enter {code} in the field you left open."),
    ("Complete the next step", "Here is the {role} you asked for: {code}. Return to the page to {action}."),
    ("A short message about your request", "You can {action} with the following {role}.\n{code}\nKeep this message open until you finish."),
    ("The value for your next screen", "When you are ready to {action}, the {role} field should contain {code}."),
    ("Continue where you stopped", "We prepared {code} as your {role}. Use it only to {action}."),
    ("One more field to fill", "Your next step is to {action}. Copy this {role} exactly: {code}."),
    ("Regarding the request you started", "For the request to {action}, we assigned the {role} below.\n{code}"),
    ("Your {role} is ready", "The requested value is {code}. This is a {role}, provided so you can {action}."),
    ("Please return to the open page", "The page where you can {action} asks for a {role}; supply {code}."),
    ("Details for completing your request", "Purpose: {action}.\nRequested field: {role}.\nValue: {code}."),
    ("A note from the service desk", "You asked us how to {action}. The {role} to enter is {code}."),
    ("The next action is available", "Paste {code} into the {role} box when you {action}."),
    ("This completes our response", "Below is your {role}, which lets you {action}:\n{code}\nThat is the complete value."),
    ("Information you requested", "To proceed with the request to {action}, use the {role} shown between the lines.\n---\n{code}\n---"),
    ("Keep the page open", "The {role} displayed here belongs to the request to {action}: {code}."),
    ("Ready for the next step", "Please {action} using {code}. The value is your {role}, including any leading zeroes."),
    ("Here are your request details", "Action requested: {action}. The associated {role} reads {code}."),
    ("The requested field is populated", "Use this exact text for the {role}: {code}. It applies when you {action}."),
    ("Your value has been prepared", "If you still intend to {action}, return to the site with this {role}: {code}."),
    ("Instructions for the open form", "Find the {role} entry on the form used to {action}. Enter {code} there."),
    ("A response to your latest request", "We received your request to {action}; its {role} is {code}."),
    ("The field you need", "{code}\nThe text above is the {role} for the action to {action}."),
    ("Use the value in this message", "When the service asks for the {role}, provide {code} to {action}."),
    ("Next-step details enclosed", "For your convenience, the {role} is {code}; its purpose is to help you {action}."),
    ("Request handoff", "You can leave this message and {action} now. Take the {role} {code} with you."),
    ("Continue your pending action", "The {role} attached to your request to {action} has the value {code}."),
    ("The requested text", "Copy the entire {role}, {code}, when you return to {action}."),
    ("A field value for you", "We have supplied a {role} to help you {action}. The supplied text is {code}."),
    ("Your instructions are below", "First return to the form to {action}. Then place {code} in its {role} field."),
    ("Response for the active page", "The {role} is shown here as {code}. Use that value on the page where you {action}."),
    ("Nothing else to enter", "For this request, all you need in the {role} field is {code}. Continue to {action}."),
    ("The requested next step", "To finish your request to {action}, the {role} we supplied is {code}."),
    # Development: eight held-out phrasings.
    ("Your pending form can continue", "Put {code} where the form asks for the {role}; the form is used to {action}."),
    ("A value for your pending request", "We are sending the {role} for you to {action}. It appears on this line: {code}."),
    ("Read this before returning", "The next screen lets you {action} after you supply {code} as the {role}."),
    ("Response to the open workflow", "Under the heading {role}, enter the text {code} and continue to {action}."),
    ("Your request has a field value", "The value {code} belongs in the {role} field, for the action to {action}."),
    ("Details from the pending workflow", "Use the {role} printed below whenever you are ready to {action}.\nValue supplied: {code}"),
    ("Follow-up on your request", "We assigned your request to {action} the following {role}: {code}."),
    ("The page is waiting for this", "For the {role} field, type {code}. That is the field needed to {action}."),
    # Calibration: eight other phrasings; not development thresholds plus test.
    ("Your next-screen value", "You will be able to {action} after entering this {role}: {code}."),
    ("Instructions accompanying your request", "The text to copy is {code}; its field label is {role}, and its purpose is to {action}."),
    ("Reply about the value you requested", "The {role} requested for the action to {action} is enclosed here: [{code}]."),
    ("Ready to return to the form", "On returning to {action}, use {code} for the item labelled {role}."),
    ("This value belongs to your request", "Your request to {action} needs a {role}. We supplied {code} for that field."),
    ("Field details from your request", "Field name: {role}.\nText to place in it: {code}.\nUse the form to {action}."),
    ("Return with the following value", "Take {code} back to the form, where it serves as your {role} to {action}."),
    ("A short reply with the requested value", "The requested {role} is written as {code}. Its associated action is to {action}."),
    # Certification: never used to select training hyperparameters.
    ("A field is waiting on your page", "The page to {action} is waiting for its {role}. Fill that field with {code}."),
    ("Here is what the form requested", "You requested a {role} so you could {action}; we have supplied {code}."),
    ("Your response from the service", "In the {role} field, preserve the text exactly as shown: {code}. Then continue to {action}."),
    ("The remaining form detail", "What remains is to {action} with your {role}. Here is the value for it: {code}."),
    ("A response for the waiting screen", "The waiting screen uses the {role} {code} for the action to {action}."),
    ("Your requested value follows", "To {action}, fill the {role} entry with the entire value on the next line.\n{code}"),
    ("Instructions from the service", "Use {code} as the {role} associated with the request to {action}."),
    ("The form detail you asked about", "For the operation to {action}, the field called {role} accepts the supplied value {code}."),
    # Synthetic test: not the separately authored real/challenge evaluation.
    ("A detail for the operation you opened", "The operation to {action} asks you to bring back a {role}. Bring back {code}."),
    ("Your value for the awaiting step", "A {role} is needed before you can {action}; the one we supplied reads {code}."),
    ("Reply for the step in progress", "Continue to {action} by filling the field marked {role} with this text: {code}."),
    ("The open step has a response", "We supplied {code} in response to your request for a {role} to {action}."),
    ("Use these details on your page", "Where the page says {role}, write {code}. That page is where you can {action}."),
    ("Requested input for your operation", "For the operation to {action}, use the following input.\n{role}: {code}"),
    ("The requested item is enclosed", "Your {role} for the request to {action} appears between the brackets: ({code})."),
    ("A reply to help you continue", "Return to {action} with the {role} we generated. The text of that value is {code}."),
)


def _family_split(index: int) -> str:
    return "train" if index < 32 else SPLITS[1 + (index - 32) // 8]


FAMILIES = tuple(
    Family(f"phrase_{index + 1:02d}", _family_split(index), subject, body)
    for index, (subject, body) in enumerate(_PHRASINGS)
)

# These words are shared training vocabulary, not an independent language test.
_SEMANTICS = {
    "auth": (("sign-in code", "sign in to your account"), ("email verification code", "verify your email address"), ("one-time login code", "complete your account login")),
    "reset": (("password reset code", "reset your password"), ("reset verification code", "choose a new account password")),
    "transaction": (("payment authorization code", "authorize this payment"), ("transfer confirmation code", "confirm the bank transfer")),
    "coupon": (("discount code", "redeem a shopping discount"), ("promotional coupon", "claim the advertised promotion")),
    "reference": (("support reference", "look up your support request"), ("order reference", "track your order")),
    "other": (("permanent account password", "use your permanent account password"), ("backup recovery value", "store your backup recovery value")),
    "unresolved": (("requested code", "continue your request"), ("supplied value", "complete the next step")),
}


@dataclass(frozen=True)
class Slot:
    key: str
    value: str
    purpose: str
    status: str
    role: str
    action: str


@dataclass(frozen=True)
class MessageView:
    id: str
    scene_id: str
    family: str
    split: str
    variant: str
    subject: str
    body: str
    html: str
    slots: tuple[Slot, ...]
    tags: tuple[str, ...]


def _value(rng: random.Random, form: str) -> str:
    digits = "".join(rng.choice("0123456789") for _ in range(6))
    letters = "".join(rng.choice("ABCDEFGHJKLMNPQRSTUVWXYZ") for _ in range(6))
    if form == "zero_numeric":
        return "00" + digits[2:]
    if form == "alpha":
        return letters
    if form == "mixed":
        return letters[:2] + digits[:2] + letters[2:4]
    if form == "hyphenated":
        return letters[:2] + digits[:2] + "-" + letters[2:4] + digits[2:4]
    if form == "spaced":
        return digits[:3] + " " + digits[3:]
    if form == "arabic_indic":
        return digits.translate(str.maketrans("0123456789", "٠١٢٣٤٥٦٧٨٩"))
    if form == "fullwidth":
        return digits.translate(str.maketrans("0123456789", "０１２３４５６７８９"))
    return digits


def _unique_value(rng: random.Random, form: str, used: list[str]) -> str:
    for _ in range(1000):
        value = _value(rng, form)
        if all(value not in other and other not in value for other in used):
            used.append(value)
            return value
    raise RuntimeError("could not draw distinct source slot values")


def _slot(key: str, purpose: str, status: str, value: str, rng: random.Random) -> Slot:
    role, action = rng.choice(_SEMANTICS[purpose])
    return Slot(key, value, purpose, status, role, action)


def _render(family: Family, slots: tuple[Slot, ...], mode: str, variant: str) -> tuple[str, str, str]:
    main = next((slot for slot in slots if slot.key == "main"), None)
    fields = dict(role=main.role if main else "verification code", action=main.action if main else "verify your email address", code=main.value if main else "not yet issued")
    subject, body = family.subject.format(**fields), family.body.format(**fields)
    if main is None:
        body += "\nNo code value has been issued or included in this message. Please wait for a later message."
    elif main.status == "example":
        body += "\nThe value above is only a worked example for training. It is not an active code."
    elif main.status == "old":
        body += "\nThe value above has expired and must not be used. No replacement is included."
    elif main.status == "unresolved":
        body += "\nNo description of this request or the purpose of the supplied value was provided."
    for slot in slots:
        if slot.key == "main":
            continue
        if slot.status == "old":
            body += f"\nThe previous {slot.role} {slot.value} is superseded; use the current value above instead."
        elif slot.key == "second":
            body += f"\nFor a separate account, use the {slot.role} {slot.value} to {slot.action}."
        else:
            body += f"\nSeparately, your {slot.role} is {slot.value}; it is used to {slot.action}."
    if variant != "html":
        return subject, body, ""
    paragraphs = []
    for line in body.splitlines():
        rendered = html_lib.escape(line)
        for slot in slots:
            midpoint = len(slot.value) // 2
            marked = "<strong><span>" + html_lib.escape(slot.value[:midpoint]) + "</span><span>" + html_lib.escape(slot.value[midpoint:]) + "</span></strong>"
            rendered = rendered.replace(html_lib.escape(slot.value), marked)
        paragraphs.append("<tr><td><p>" + rendered + "</p></td></tr>")
    return subject, body, "<html><body><table>" + "".join(paragraphs) + "</table></body></html>"


def scene_views(family: Family, index: int, seed: int) -> Iterator[MessageView]:
    """Make four related views; all semantic labels originate before rendering."""
    rng = random.Random(f"{GENERATOR_VERSION}:{seed}:{family.id}:{index}")
    family_round = index // sum(item.split == family.split for item in FAMILIES)
    family_number = int(family.id.rsplit("_", 1)[1]) - 1
    form = FORMATS[(family_number + 3 * family_round) % len(FORMATS)]
    modes = ("auth", "reset", "transaction", "mixed_intent", "multiple", "old_new", "no_code", "ambiguous", "example", "old_only", "persistent_credential")
    mode = modes[(family_number + family_round) % len(modes)]
    purpose = {"reset": "reset", "transaction": "transaction", "ambiguous": "unresolved", "persistent_credential": "other"}.get(mode, "auth")
    status = {"ambiguous": "unresolved", "example": "example", "old_only": "old"}.get(mode, "current")
    used: list[str] = []
    slots: list[Slot] = []
    if mode != "no_code":
        slots.append(_slot("main", purpose, status, _unique_value(rng, form, used), rng))
    if mode == "multiple":
        slots.append(_slot("second", "reset", "current", _unique_value(rng, "mixed", used), rng))
    if mode == "old_new":
        slots.append(_slot("old", "auth", "old", _unique_value(rng, form, used), rng))
    if mode == "mixed_intent":
        slots.append(_slot("distractor", "coupon", "current", _unique_value(rng, form, used), rng))
    if index % 3 == 0:
        slots.append(_slot("reference", "reference", "current", _unique_value(rng, "numeric", used), rng))
    scene_id = f"{family.id}-seed{seed}-{index:07d}"
    base_slots = tuple(slots)
    for variant in VARIANTS:
        variant_slots = base_slots
        if variant == "value_substitution":
            used = [slot.value for slot in base_slots]
            variant_slots = tuple(replace(slot, value=_unique_value(rng, form if slot.key in ("main", "old", "distractor") else "mixed" if slot.key == "second" else "numeric", used)) for slot in base_slots)
        elif variant == "role_flip" and mode != "no_code":
            flipped = []
            for slot in base_slots:
                target = "coupon" if slot.purpose in ("auth", "reset", "transaction") else "auth"
                flipped.append(_slot(slot.key, target, "current" if slot.status == "unresolved" else slot.status, slot.value, rng))
            variant_slots = tuple(flipped)
        subject, body, html = _render(family, variant_slots, mode, variant)
        tags = ["synthetic", "shared_generator", mode, "format:" + form]
        if variant == "html":
            tags.extend(("html", "split_inline_nodes"))
        yield MessageView(scene_id + ":" + variant, scene_id, family.id, family.split, variant, subject, body, html, variant_slots, tuple(tags))


def iter_views(counts: Mapping[str, int], seed: int) -> Iterator[MessageView]:
    unknown = set(counts) - set(SPLITS)
    if unknown:
        raise ValueError(f"unknown split counts: {unknown}")
    for split in SPLITS:
        count = counts.get(split, 0)
        if type(count) is not int or count < 0:
            raise ValueError(f"scene count for {split} must be a nonnegative integer")
        families = [family for family in FAMILIES if family.split == split]
        for index in range(count):
            yield from scene_views(families[index % len(families)], index, seed)

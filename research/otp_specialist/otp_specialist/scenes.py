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

GENERATOR_VERSION = "manual-scenes-v2"
VARIANTS = ("base", "value_substitution", "role_flip", "html")
FORMATS = ("zero_numeric", "numeric", "alpha", "mixed", "hyphenated", "spaced", "arabic_indic", "fullwidth")


@dataclass(frozen=True)
class Family:
    id: str
    split: str
    subject: str
    body: str
    slot_plan: tuple[tuple[str, str, str], ...] = ()
    counter_subject: str = ""
    counter_body: str = ""
    counter_plan: tuple[tuple[str, str, str], ...] = ()
    features: tuple[str, ...] = ()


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


LEGACY_FAMILIES = tuple(
    Family(f"phrase_{index + 1:02d}", _family_split(index), subject, body)
    for index, (subject, body) in enumerate(_PHRASINGS)
)


# New training-only language, each with an explicitly authored semantic
# counterfactual. These are synthetic writing, not harvested real email.
_NATURAL_FAMILIES = (
    ("Finish signing in", "Almost there. Enter {code} in the browser to finish signing in. If this wasn't you, you can ignore this message.",
     "Your weekend offer", "Almost there. Enter {code} at checkout to take the weekend discount. The offer applies to your next basket.",
     (("code", "auth", "current"),), (("code", "coupon", "current"),), ()),
    ("Confirm it's you", "Someone is trying to open your account. Type {code} on the waiting screen to confirm it's you.",
     "Your parcel is on its way", "We have handed your parcel to the carrier. Type {code} into the tracking page to follow its journey.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ()),
    ("Is this your email address?", "Thanks for joining us. To confirm that this address belongs to you, copy {code} into the confirmation box.",
     "Thanks for shopping with us", "Thanks for joining our mailing list. To claim your welcome discount, copy {code} into the voucher box.",
     (("code", "auth", "current"),), (("code", "coupon", "current"),), ()),
    ("Approve the new device", "A new device is waiting for access to your profile. Give it {code} to approve this sign-in. Keep it private.",
     "Device repair update", "Your device is waiting at the repair desk. Give the desk {code} to find the repair ticket. Keep it for your records.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ()),
    ("Continue in the app", "Go back to the app and enter {code}. This will finish logging you in on the tablet you just added.",
     "Continue with your purchase", "Go back to the shop and enter {code}. This will apply the member discount to the basket you just added.",
     (("code", "auth", "current"),), (("code", "coupon", "current"),), ()),
    ("Your account access request", "Paste {code} into the open browser tab. That tab is asking you to prove ownership before it signs you in.",
     "Your customer support request", "Paste {code} into the open support tab. That tab is asking for the case identifier before it shows your conversation.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ()),
    ("Choose a new password", "You asked to change a forgotten password. Enter {code} to reach the page where you can choose a replacement.",
     "Choose your next order", "You asked about the loyalty offer. Enter {code} to reduce the price when you place your next order.",
     (("code", "reset", "current"),), (("code", "coupon", "current"),), ()),
    ("Recover access to your account", "Use {code} on the recovery screen, then set a new password. We won't ask you to tell this value to support.",
     "Recover your repair details", "Use {code} on the repairs screen, then open your case history. The value identifies the repair, not your identity.",
     (("code", "reset", "current"),), (("code", "reference", "current"),), ()),
    ("Password change requested", "The request to replace your password is waiting. Send {code} back through the form to continue.",
     "Return label requested", "The return label is waiting in your account. Send {code} through the returns form to look up the shipment.",
     (("code", "reset", "current"),), (("code", "reference", "current"),), ()),
    ("Approve this payment", "Before the payment can leave your account, enter {code} in the approval dialog. Never read it out to a caller.",
     "Receipt for your payment", "Your payment is complete. The receipt number is {code}; quote it if you need a copy of the receipt.",
     (("code", "transaction", "current"),), (("code", "reference", "current"),), ()),
    ("Your transfer needs confirmation", "Return to your banking app and enter {code} to authorize the transfer you started. Check the recipient before you approve.",
     "Your transfer has arrived", "The transfer is complete and its statement reference is {code}. Keep the reference with your records.",
     (("code", "transaction", "current"),), (("code", "reference", "current"),), ()),
    ("Release the pending transaction", "The transaction remains pending until you supply {code} on the confirmation screen. This authorizes that transaction only.",
     "Review the pending invoice", "The invoice remains in your account under number {code}. This number identifies the invoice when you contact billing.",
     (("code", "transaction", "current"),), (("code", "reference", "current"),), ()),
    ("Secure your checkout", "Your bank is asking for one more check. Enter {code} in the bank's challenge to authorize the purchase.",
     "Save at checkout", "Your basket qualifies for a special offer. Enter {code} in the shop's promotion box to reduce the purchase price.",
     (("code", "transaction", "current"),), (("code", "coupon", "current"),), ()),
    ("Welcome back", "We noticed you're signing in from a different browser. It needs {code} before it can open your account.",
     "Welcome to the sale", "We noticed you saved a basket. It qualifies for a discount when you apply {code} before paying.",
     (("code", "auth", "current"),), (("code", "coupon", "current"),), ()),
    ("Two accounts, two sign-ins", "For your personal account, enter {code} to sign in. For the work account, enter {second} on its separate sign-in page.",
     "Two orders, two receipts", "For your personal order, the receipt number is {code}. For the work order, the receipt number is {second}.",
     (("code", "auth", "current"), ("second", "auth", "current")), (("code", "reference", "current"), ("second", "reference", "current")), ()),
    ("Sign in and see your member offer", "Finish signing in with {code}. Once you're in, apply {coupon} at checkout for the member offer.",
     "A member offer and a sign-in", "Apply {code} at checkout for the member offer. To sign in first, use {coupon} on the login screen.",
     (("code", "auth", "current"), ("coupon", "coupon", "current")), (("code", "coupon", "current"), ("coupon", "auth", "current")), ()),
    ("Access your delivery account", "Your parcel reference is {reference}. To sign in and see the delivery options, enter {code} in the login dialog.",
     "Delivery details for your sign-in", "Enter {reference} in the login dialog to open your delivery account. The parcel reference to look up afterward is {code}.",
     (("code", "auth", "current"), ("reference", "reference", "current")), (("code", "reference", "current"), ("reference", "auth", "current")), ()),
    ("Use the replacement sign-in value", "We replaced the earlier sign-in value {previous}. Use {code} instead to finish logging in; the earlier value is no longer valid.",
     "Your earlier sign-in value was restored", "The replacement {code} was cancelled. Use the restored sign-in value {previous} instead to finish logging in.",
     (("code", "auth", "current"), ("previous", "auth", "old")), (("code", "auth", "old"), ("previous", "auth", "current")), ()),
    ("A newer password reset request", "Use {code} to replace your password. Your earlier reset value {previous} was invalidated when this request was made.",
     "The latest reset request was cancelled", "The reset value {code} was cancelled. The current password reset value is {previous}; use that one to choose a password.",
     (("code", "reset", "current"), ("previous", "reset", "old")), (("code", "reset", "old"), ("previous", "reset", "current")), ()),
    ("Finish your sign-in", "Your sign-in value is {code}.\nFor convenience, here it is again: {code}. Both occurrences refer to the same sign-in.",
     "Your order reference", "Your order reference is {code}.\nFor convenience, here it is again: {code}. Both occurrences refer to the same order.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ("repeated_value",)),
    ("{code} — confirm your email", "Enter the value from this subject line to confirm that you own this email address.",
     "{code} — your parcel reference", "The identifier in this subject line is the parcel tracking reference for your records.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ("subject_value",)),
    ("Sign-in value {code}", "To finish signing in, enter {code}. This is the same value shown in the subject.",
     "Receipt number {code}", "For your accounting records, the receipt number is {code}. This is the same number shown in the subject.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ("subject_value", "repeated_value")),
    ("Confirm your account access", "The value at the end of this message is needed to finish signing in.\n{bridge}\nEnter this on the sign-in page: {code}.",
     "Your delivery status", "The identifier at the end of this message is the parcel tracking reference.\n{bridge}\nEnter this on the carrier's tracking page: {code}.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ("distant_evidence",)),
    ("One item to return to your browser", "{code}\n{bridge}\nThe value at the top lets you finish logging in. Put it in the waiting sign-in box.",
     "One item for your records", "{code}\n{bridge}\nThe value at the top identifies your support ticket. Quote it when asking about that ticket.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ("distant_evidence",)),
    ("Payment confirmation and invoice", "Invoice: {reference}.\nTo authorize payment of that invoice, supply {code} in your banking app.",
     "Payment receipt and account access", "Receipt: {code}.\nTo sign in and see that receipt, supply {reference} in the login form.",
     (("code", "transaction", "current"), ("reference", "reference", "current")), (("code", "reference", "current"), ("reference", "auth", "current")), ()),
    ("Your basket is waiting", "The items you selected are still saved. Apply {code} in the discount field if you decide to place the order.",
     "Your account is waiting", "The page you opened is still waiting. Enter {code} in the verification field to finish signing in.",
     (("code", "coupon", "current"),), (("code", "auth", "current"),), ()),
    ("Recent account activity", "A sign-in to your account completed successfully. The audit event identifier is {code}. Review activity in your account settings if you do not recognize it.",
     "Confirm recent account activity", "A sign-in to your account is waiting for you. Enter {code} to confirm it's you before access is granted.",
     (("code", "reference", "current"),), (("code", "auth", "current"),), ()),
    ("As requested", "Here is what you asked for: {code}. Return to the page where you started.",
     "Your sign-in request", "Here is what you need to finish signing in: {code}. Return to the login page where you started.",
     (("code", "unresolved", "current"),), (("code", "auth", "current"),), ("underspecified_intent",)),
    ("A delayed sign-in message", "This message was delayed. The sign-in value is {code}, but we cannot tell whether it is still active or has been replaced.",
     "Your current sign-in message", "Use {code} to finish the sign-in you just started. This is the value supplied for your current request.",
     (("code", "auth", "unresolved"),), (("code", "auth", "current"),), ("uncertain_time",)),
    ("Your account credentials", "The permanent password assigned to this training account is {code}. Save it for subsequent logins until you change it.",
     "Replace your account password", "Use {code} once on the reset screen to replace your account password. It belongs to this reset request.",
     (("code", "other", "current"),), (("code", "reset", "current"),), ("persistent_credential",)),
    ("Store your recovery values", "Keep these backup recovery values somewhere safe: {code} and {second}. They are recovery credentials for future use.",
     "Sign in to both accounts", "Use {code} to finish signing in to your personal account. Use {second} to finish the separate work-account sign-in.",
     (("code", "other", "current"), ("second", "other", "current")), (("code", "auth", "current"), ("second", "auth", "current")), ("recovery_list",)),
    ("How the sign-in screen works", "The illustration uses {code} as an example of a sign-in value. It is demonstration text, not an issued credential.",
     "Complete your sign-in now", "Your issued sign-in value is {code}. Enter it on the waiting screen to open your account.",
     (("code", "auth", "example"),), (("code", "auth", "current"),), ()),
    ("Finish accessing your account", "Enter {code} to finish accessing your account in the browser. This message contains the value for that sign-in.",
     "Your shipment update", "Shipment {code} is now in transit. This message contains the tracking identifier for that parcel.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ("hidden_html",)),
    ("Latest sign-in response", "Use {code} for the sign-in you are completing now. This reply replaces earlier messages in the conversation.",
     "Latest support response", "Support case {code} has a new reply. This identifier belongs to the case discussed in the conversation.",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ("quoted_history",)),
    ("Your browser confirmation", "To confirm the browser sign-in, enter {code} on the page that requested it. You can also review your security settings below.",
     "Your browser promotion", "To claim the browser-store promotion, enter {code} in the checkout voucher field. You can also review your shopping preferences below.",
     (("code", "auth", "current"),), (("code", "coupon", "current"),), ("link_destination",)),
    ("Confirm this email for your profile", "Please enter {code} in your profile's email-confirmation field.\n{footer}",
     "Your profile billing reference", "Please quote billing reference {code} if you contact the accounts team.\n{footer}",
     (("code", "auth", "current"),), (("code", "reference", "current"),), ("long_footer",)),
)

NATURAL_FAMILIES = tuple(
    Family(f"natural_{index + 1:02d}", "train", subject, body, plan,
           counter_subject, counter_body, counter_plan, features)
    for index, (subject, body, counter_subject, counter_body, plan, counter_plan, features)
    in enumerate(_NATURAL_FAMILIES)
)
FAMILIES = LEGACY_FAMILIES + NATURAL_FAMILIES

# Ordinary negative mail. Banks are disjoint across splits; several families
# in a split share this bank and the manifest discloses that correlation.
_NEGATIVE_MESSAGES = {
    "train": (
        ("Your order receipt", "Thanks for your purchase. Order {reference} is being prepared. The total charged was {amount}. We will send a shipping update soon."),
        ("News from the studio", "This week we released a new collection and interviewed the people who made it. Our journal has the full story. Thanks for reading."),
        ("A parcel is on the way", "The carrier collected your parcel today. Its tracking reference is {reference}. Delivery details will appear on the carrier's website."),
        ("Appointment recorded", "Your appointment is scheduled for Friday afternoon. Booking reference: {reference}. Please arrive a little early."),
        ("We received your support request", "Your support ticket is {reference}. A member of the team will read your message and respond here."),
        ("Your subscription receipt", "Your subscription has renewed. Receipt {reference} records a charge of {amount}. Thank you for staying with us."),
        ("Account activity notice", "You signed in from a new browser earlier today. The audit event is {reference}. Visit account settings if you do not recognize this activity."),
        ("The monthly statement is ready", "Your monthly statement is available in your account. Its document reference is {reference}; the closing balance is {amount}."),
    ),
    "dev": (
        ("Invoice available", "We have prepared invoice {reference}. The amount due is {amount}. You can download the document from your billing history."),
        ("Community notes", "Our volunteers finished the garden project this week. Photos and a short interview are in the community newsletter. We hope you enjoy them."),
        ("Delivery booked", "Your delivery has been booked with the courier under consignment {reference}. We will update the estimated arrival when the van leaves."),
        ("Your table is reserved", "We look forward to welcoming you tomorrow evening. The reservation is filed under {reference}. Let us know if your plans change."),
        ("A reply has been added", "A specialist replied to ticket {reference}. Open your support history to read the response and attached instructions."),
        ("Membership payment received", "We received {amount} for your membership. The payment receipt is {reference}. Your benefits continue as usual."),
        ("Browser session ended", "A browser session was closed from account settings. This change is recorded as event {reference}."),
        ("Your saved articles", "Here are this week's articles from the authors you follow. You can manage your reading preferences from your profile whenever you like."),
    ),
    "calibration": (
        ("Payment recorded", "Our accounts team recorded payment {reference} for {amount}. A copy of the receipt is available with your other documents."),
        ("From the workshop", "The latest workshop report covers the tools we tried and the lessons we learned. Read it when you have a quiet moment."),
        ("Parcel accepted at the depot", "The depot accepted shipment {reference}. The next update will appear after sorting is complete."),
        ("Your visit is confirmed", "The clinic has confirmed your visit. Please keep appointment reference {reference} with your documents."),
        ("Request assigned to a specialist", "Request {reference} is now assigned to a specialist. Their response will arrive in this conversation."),
        ("Renewal information", "Your service renewal cost {amount}. The transaction appears on your receipt as {reference}."),
        ("Security preferences updated", "Your account security preferences were changed. Audit record {reference} contains the details shown in your activity history."),
        ("A note from the editors", "The new issue features an interview, a photo essay, and recommendations from our readers. Thank you for supporting the publication."),
    ),
    "certification": (
        ("Purchase confirmation", "Purchase {reference} is complete. Your card was charged {amount}, and the receipt is stored with the order."),
        ("Research group newsletter", "The group has published its latest field notes. This edition includes a project update and details of the next open discussion."),
        ("Courier status update", "The courier is processing item {reference}. Tracking will show a delivery estimate once it reaches the local hub."),
        ("Your room booking", "Room booking {reference} has been added to the calendar. Reception will have the details when you arrive."),
        ("Your case remains open", "Case {reference} remains with our technical team. We will write again after they complete the investigation."),
        ("Service plan receipt", "The plan payment of {amount} has been processed. Keep receipt reference {reference} for your records."),
        ("Device removed from your profile", "A saved device was removed from your profile. The activity record for this change is {reference}."),
        ("Updates from the library", "New books have arrived and the reading room has reopened. Our bulletin contains the opening schedule and staff recommendations."),
    ),
    "test": (
        ("Your account invoice", "Invoice reference {reference} is now available. The invoice total is {amount}. View the itemized document in your account."),
        ("This week's exhibition", "The gallery's new exhibition opens this weekend. The curators have shared a short introduction and a selection of photographs."),
        ("Shipment left the warehouse", "Shipment {reference} has left the warehouse. Its progress will be shown on the delivery tracking page."),
        ("Reservation details", "Your reservation is saved as {reference}. The host has received your arrival details and will welcome you on the day."),
        ("An update on your enquiry", "Enquiry {reference} has been passed to the appropriate department. Their answer will be added to your message history."),
        ("Your regular payment", "The regular payment of {amount} was received. It is listed under payment reference {reference} in your statement."),
        ("A session was closed", "An account session was closed successfully. Its record number is {reference}; review your activity page for further details."),
        ("Notes from the association", "Members shared project updates at the latest meeting. The minutes and photographs are now available in the association's bulletin."),
    ),
}

_BRIDGE = "\n\n".join((
    "You can manage your notification preferences from your profile. Changes to those preferences affect future messages and do not alter a request already in progress.",
    "If the page is still open in another window, leave it there while you read this message. Your display settings and language preferences remain available from the menu.",
    "Our help center describes how to find recent activity, update contact details, and review settings. The help articles can be read without changing the information in this message.",
    "A shared device may have several browser profiles. Check which profile is open before continuing so that you return to the same page that you started from.",
    "Notification delivery can be delayed while a device is offline. Keep this message available if you want to return to it after reconnecting.",
))
_FOOTER = "\n\n".join((
    "About your notifications: You received this message because an action was started using this email address. You can review your communication preferences from your account profile.",
    "Help and accessibility: Our support pages include keyboard navigation instructions, display options, and descriptions of common account settings. Let us know if something is difficult to use.",
    "Privacy: Your account profile contains the contact details you supplied. You can review and update those details in settings. Please avoid sharing private account information in a public forum.",
    "About this service: We send updates about requests, billing, and account preferences. Replies to this automated mailbox may take longer to reach the relevant support team.",
))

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
    occurrences: int = 1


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
    excluded_values: tuple[str, ...] = ()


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


def _negative_template(family: Family) -> tuple[str, str]:
    number = int(family.id.rsplit("_", 1)[1]) - 1
    return _NEGATIVE_MESSAGES[family.split][number % len(_NEGATIVE_MESSAGES[family.split])]


def _negative_slots(family: Family, rng: random.Random) -> tuple[Slot, ...]:
    _, template = _negative_template(family)
    result = []
    if "{reference}" in template:
        result.append(_slot("reference", "reference", "current", _value(rng, "numeric"), rng))
    if "{amount}" in template:
        amount = f"{rng.randrange(10, 500)}.{rng.randrange(100):02d}"
        result.append(Slot("amount", amount, "other", "current", "amount", "review the amount"))
    return tuple(result)


def _html_body(body: str, slots: tuple[Slot, ...], extra: str = "") -> str:
    paragraphs = []
    for line in body.splitlines():
        rendered = html_lib.escape(line)
        for slot in slots:
            midpoint = len(slot.value) // 2
            marked = "<strong><span>" + html_lib.escape(slot.value[:midpoint]) + "</span><span>" + html_lib.escape(slot.value[midpoint:]) + "</span></strong>"
            rendered = rendered.replace(html_lib.escape(slot.value), marked)
        paragraphs.append("<tr><td><p>" + rendered + "</p></td></tr>")
    return "<html><body><table>" + "".join(paragraphs) + "</table>" + extra + "</body></html>"


def _render(family: Family, slots: tuple[Slot, ...], mode: str, variant: str) -> tuple[str, str, str]:
    main = next((slot for slot in slots if slot.key == "main"), None)
    if mode == "no_code":
        subject, template = _negative_template(family)
        body = template.format(**{slot.key: slot.value for slot in slots})
        return subject, body, _html_body(body, slots) if variant == "html" else ""
    if main is None:
        raise ValueError("a non-negative legacy scene requires its main slot")
    fields = dict(role=main.role, action=main.action, code=main.value)
    subject, body = family.subject.format(**fields), family.body.format(**fields)
    if main.status == "example":
        body += "\nThe value above is only a worked example for training. It is not an active code."
    elif main.status == "old":
        body += "\nThe value above has expired and must not be used. No replacement is included."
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
    return subject, body, _html_body(body, slots)


def _replacement_value(slot: Slot, rng: random.Random, form: str, used: list[str]) -> str:
    if slot.key == "amount":
        digits = len(slot.value.partition(".")[0])
        for _ in range(1000):
            value = f"{rng.randrange(10 ** (digits - 1), 10 ** digits)}.{rng.randrange(100):02d}"
            if all(value not in previous and previous not in value for previous in used):
                used.append(value)
                return value
        raise RuntimeError("could not draw a distinct amount")
    shape = form if slot.key in ("main", "code", "old", "distractor", "previous", "coupon") else "mixed" if slot.key == "second" else "numeric"
    return _unique_value(rng, shape, used)


def _natural_views(family: Family, index: int, seed: int) -> Iterator[MessageView]:
    rng = random.Random(f"{GENERATOR_VERSION}:{seed}:{family.id}:{index}")
    family_number = int(family.id.rsplit("_", 1)[1]) - 1
    family_round = index // sum(item.split == family.split for item in FAMILIES)
    form = FORMATS[(family_number + 3 * family_round) % len(FORMATS)]
    used: list[str] = []
    base_slots = tuple(_slot(key, purpose, status, _unique_value(rng, "mixed" if key == "second" else "numeric" if key == "reference" else form, used), rng)
                       for key, purpose, status in family.slot_plan)
    excluded = {feature: _unique_value(rng, "numeric", used)
                for feature in family.features if feature in ("hidden_html", "quoted_history", "link_destination")}
    active = {slot.value for slot in base_slots if slot.purpose in ("auth", "reset", "transaction") and slot.status == "current"}
    mode = "multiple" if len(active) > 1 else "mixed_intent" if active and len(base_slots) > 1 else base_slots[0].purpose
    scene_id = f"{GENERATOR_VERSION}:{family.id}-seed{seed}-{index:07d}"
    for variant in VARIANTS:
        slots = base_slots
        subject_template, body_template = family.subject, family.body
        if variant == "value_substitution":
            previous_values = [*used]
            slots = tuple(replace(slot, value=_replacement_value(slot, rng, form, previous_values)) for slot in base_slots)
        elif variant == "role_flip":
            plan = {key: (purpose, status) for key, purpose, status in family.counter_plan}
            slots = tuple(replace(slot, purpose=plan[slot.key][0], status=plan[slot.key][1]) for slot in base_slots)
            subject_template, body_template = family.counter_subject, family.counter_body
        slots = tuple(replace(slot, occurrences=subject_template.count("{" + slot.key + "}") + body_template.count("{" + slot.key + "}")) for slot in slots)
        if any(slot.occurrences < 1 for slot in slots):
            raise ValueError(f"{family.id}: every annotated slot must appear in the selected template")
        fields = {slot.key: slot.value for slot in slots} | {"bridge": _BRIDGE, "footer": _FOOTER}
        subject = subject_template.format(**fields)
        visible_body = body_template.format(**fields)
        body, html, excluded_values = visible_body, "", []
        tags = ["synthetic", "shared_generator", "style:natural_email", "scene_mode:" + mode, "format:" + form]
        tags.extend("source_feature:" + feature for feature in family.features)
        extra_html = ""
        if "quoted_history" in excluded:
            value = excluded["quoted_history"]
            body += f"\n\n> Earlier message: enter {value} to sign in."
            extra_html += f"<blockquote>Earlier message: enter {value} to sign in.</blockquote>"
            excluded_values.append(value)
            tags.append("excluded_source:quoted_history")
        if variant == "html":
            if "hidden_html" in excluded:
                value = excluded["hidden_html"]
                extra_html += f'<div style="display:none">Enter {value} to sign in.</div>'
                excluded_values.append(value)
                tags.append("excluded_source:hidden_html")
            if "link_destination" in excluded:
                value = excluded["link_destination"]
                extra_html += f'<p><a href="https://example.invalid/preferences?token={value}">Review your preferences</a></p>'
                excluded_values.append(value)
                tags.append("excluded_source:link_destination")
            html = _html_body(visible_body, slots, extra_html)
            tags.extend(("html", "split_inline_nodes"))
        yield MessageView(scene_id + ":" + variant, scene_id, family.id, family.split, variant,
                          subject, body, html, slots, tuple(tags), tuple(excluded_values))


def scene_views(family: Family, index: int, seed: int) -> Iterator[MessageView]:
    """Make four related views; all semantic labels originate before rendering."""
    if family.slot_plan:
        yield from _natural_views(family, index, seed)
        return
    rng = random.Random(f"{GENERATOR_VERSION}:{seed}:{family.id}:{index}")
    family_round = index // sum(item.split == family.split for item in FAMILIES)
    family_number = int(family.id.rsplit("_", 1)[1]) - 1
    form = FORMATS[(family_number + 3 * family_round) % len(FORMATS)]
    modes = ("auth", "reset", "transaction", "mixed_intent", "multiple", "old_new", "no_code", "ambiguous", "example", "old_only", "persistent_credential")
    mode = modes[(family_number + family_round) % len(modes)]
    purpose = {"reset": "reset", "transaction": "transaction", "ambiguous": "unresolved", "persistent_credential": "other"}.get(mode, "auth")
    status = {"example": "example", "old_only": "old"}.get(mode, "current")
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
    if index % 3 == 0 and mode != "no_code":
        slots.append(_slot("reference", "reference", "current", _unique_value(rng, "numeric", used), rng))
    scene_id = f"{GENERATOR_VERSION}:{family.id}-seed{seed}-{index:07d}"
    base_slots = _negative_slots(family, rng) if mode == "no_code" else tuple(slots)
    for variant in VARIANTS:
        variant_slots = base_slots
        if variant == "value_substitution":
            used = [slot.value for slot in base_slots]
            variant_slots = tuple(replace(slot, value=_replacement_value(slot, rng, form, used)) for slot in base_slots)
        elif variant == "role_flip" and mode != "no_code":
            flipped = []
            for slot in base_slots:
                target = "coupon" if slot.purpose in ("auth", "reset", "transaction") else "auth"
                flipped.append(_slot(slot.key, target, "current" if slot.status == "unresolved" else slot.status, slot.value, rng))
            variant_slots = tuple(flipped)
        subject, body, html = _render(family, variant_slots, mode, variant)
        tags = ["synthetic", "shared_generator", "style:role_action_scaffold", "scene_mode:" + mode, "format:" + form]
        if mode == "no_code":
            tags.append(f"negative_template:{family.split}:{family_number % 8}")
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

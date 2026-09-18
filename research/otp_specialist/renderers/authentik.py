"""Run original authentik email wrapper/templates in an isolated Django runtime."""
import ast
import datetime
import importlib.util
import json
from pathlib import Path
import sys
from types import SimpleNamespace
from unittest.mock import patch


def source_default_subject(path, class_name):
    tree = ast.parse(Path(path).read_text())
    classes = [node for node in tree.body if isinstance(node, ast.ClassDef) and node.name == class_name]
    if len(classes) != 1:
        raise ValueError("Missing or ambiguous native stage class")
    values = [keyword.value for statement in classes[0].body if isinstance(statement, ast.Assign)
              and any(isinstance(target, ast.Name) and target.id == "subject" for target in statement.targets)
              and isinstance(statement.value, ast.Call) for keyword in statement.value.keywords if keyword.arg == "default"]
    if len(values) != 1 or not isinstance(values[0], ast.Constant) or not isinstance(values[0].value, str):
        raise ValueError("Unsupported native subject default")
    return values[0].value


def load_original(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    if spec is None or spec.loader is None:
        raise ValueError("Cannot load native source module")
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


class FixedDateTime(datetime.datetime):
    @classmethod
    def now(cls, tz=None):
        fixed = cls(2030, 1, 1, tzinfo=datetime.timezone.utc)
        return fixed.astimezone(tz) if tz else fixed.replace(tzinfo=None)


def render(request):
    import django
    from django.conf import settings
    base = Path(request["root"])
    stages = base / "authentik/stages"
    load_original(stages / "email/templatetags/authentik_stages_email.py", "native_authentik_email_tags")
    settings.configure(USE_I18N=True, USE_TZ=True, LANGUAGE_CODE="en", TIME_ZONE="UTC",
                       DEFAULT_CHARSET="utf-8", INSTALLED_APPS=["django.contrib.humanize", "django.contrib.staticfiles"],
                       TEMPLATES=[{"BACKEND": "django.template.backends.django.DjangoTemplates",
                                   "DIRS": [str(stages / "authenticator_email/templates"), str(stages / "email/templates")],
                                   "OPTIONS": {"libraries": {"authentik_stages_email": "native_authentik_email_tags"}}}])
    django.setup()
    module = load_original(stages / "email/utils.py", "native_authentik_email_utils")
    selectors = {"authenticator-email": ("authenticator_email/models.py", "AuthenticatorEmailStage", "email/email_otp.html"),
                 "account-confirmation": ("email/models.py", "EmailStage", "email/account_confirmation.html")}
    if request["name"] not in selectors:
        raise ValueError("Unsupported selected native template")
    models, class_name, template = selectors[request["name"]]
    subject = source_default_subject(stages / models, class_name)
    for suffix in ("html", "txt"):
        if not any((directory / template.replace("html", suffix)).is_file() for directory in (stages / "authenticator_email/templates", stages / "email/templates")):
            raise ValueError("Missing selected template pair; no native fallback permitted")
    context = {**request["data"], "user": SimpleNamespace(username=request["username"]),
               "expires": FixedDateTime(2030, 1, 1, 0, 10, tzinfo=datetime.timezone.utc)}
    # Only the wall clock is fixed; source templates and Django filters are intact.
    with patch("django.utils.timesince.datetime.datetime", FixedDateTime):
        message = module.TemplateEmailMessage(to=[("", "recipient@example.invalid")], subject=subject,
                                             template_name=template, template_context=context, language="en")
    alternatives = [item.content for item in message.alternatives if item.mimetype == "text/html"]
    if len(alternatives) != 1:
        raise ValueError("Native wrapper did not produce exactly one HTML alternative")
    return {"subject": str(message.subject), "body": message.body, "html": alternatives[0]}


if __name__ == "__main__":
    # A fresh process for each case keeps Django settings isolated.
    try:
        print(json.dumps(render(json.loads(sys.stdin.readline())), ensure_ascii=False))
    except Exception as error:
        print(json.dumps({"error": type(error).__name__ + ": " + str(error)}))

"""Invented source fixtures only; no official templates are rendered by tests."""
import importlib.util
from pathlib import Path
import subprocess
import sys
import tempfile
import json
import unittest

RENDERER = Path(__file__).with_name("authentik.py")
spec = importlib.util.spec_from_file_location("renderer", RENDERER)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class AuthentikRendererTests(unittest.TestCase):
    def test_native_subject_extraction_fails_on_computation(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "models.py"
            path.write_text('class Stage:\n subject = Field(default="Original")\n')
            self.assertEqual(module.source_default_subject(path, "Stage"), "Original")
            path.write_text('class Stage:\n subject = Field(default=calculate())\n')
            with self.assertRaises(ValueError):
                module.source_default_subject(path, "Stage")

    def test_original_wrapper_base_library_and_native_time_filter(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            def put(name, value):
                path = root / "authentik/stages" / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(value)
            put("authenticator_email/models.py", 'class AuthenticatorEmailStage:\n subject = Field(default="Original subject")\n')
            put("email/templatetags/authentik_stages_email.py", 'from django import template\nregister = template.Library()\n')
            put("email/templates/email/base.html", '{% load authentik_stages_email %}<main>{% block content %}{% endblock %}</main>')
            put("authenticator_email/templates/email/email_otp.html", '{% extends "email/base.html" %}{% load i18n %}{% load humanize %}{% block content %}{{token}}|{{expires|timeuntil}}{% endblock %}')
            put("authenticator_email/templates/email/email_otp.txt", '{{token}}|{{expires|timeuntil}}')
            # A deliberately distinct wrapper proves the selected source class executes.
            put("email/utils.py", 'from django.core.mail import EmailMultiAlternatives\nfrom django.template.loader import render_to_string\nclass TemplateEmailMessage(EmailMultiAlternatives):\n def __init__(self,to,subject,template_name,template_context,language):\n  super().__init__(subject=subject+" WRAPPER",body=render_to_string(template_name.replace("html","txt"),template_context))\n  self.attach_alternative(render_to_string(template_name,template_context),"text/html")\n')
            request = {"root":str(root), "name":"authenticator-email", "username":"Example", "data":{"token":"<test>"}}
            result = subprocess.run([sys.executable,str(RENDERER)],input=json.dumps(request)+"\n",text=True,capture_output=True,check=True)
            output = json.loads(result.stdout)
            self.assertNotIn("error", output)
            self.assertEqual(output["subject"], "Original subject WRAPPER")
            self.assertEqual(output["html"], "<main>&lt;test&gt;|10\u00a0minutes</main>")
            self.assertEqual(output["body"], "&lt;test&gt;|10\u00a0minutes")


if __name__ == "__main__":
    unittest.main()

# Four-case native expansion

The second prospective contract adds two selected messages each from Authelia
and authentik. It does not replace, rerender or evaluate the first 11 cases.
Both native MIME alternatives count as one message. The campaign remains 15
cases across six projects, below the declared maximum of 36.

Authelia uses its exact compiled Go text/html templates, source-derived callsite
title/button strings, and the default SMTP subject format. No custom function
is approximated: unsupported template functions fail. File-specific license
sidecars and supporting application source are included in the source closure.

Authentik uses the original `TemplateEmailMessage`, custom-tag library, native
base/child templates and source-default stage subjects. Account confirmation is
an existing selectable template with the default `EmailStage` subject; it is not
claimed to be that stage's default template setting. The isolated uv project pins
the upstream Django version, uses already-installed Python 3.14, and records all
resolved dependency wheel hashes in `django_env/uv.lock`. Only the wall clock is
fixed to make the original `timeuntil` filter reproducible. Neither the filter
nor message prose is rewritten. No application server, database or SMTP is run.

Source behavior was checked against the pinned repositories. Standalone Django
configuration and template-library registration were checked through Context7
against the [Django settings documentation](https://docs.djangoproject.com/en/5.2/topics/settings/)
and [template documentation](https://docs.djangoproject.com/en/5.2/topics/templates/).

From `research/otp_specialist`:

```sh
uv sync --project renderers/django_env --python /usr/bin/python3.14
uv run --frozen python -m unittest tests.test_provider_template_expansion -v
uv run --project renderers/django_env --frozen python renderers/test_authentik.py -v
```

In `renderers/authelia`, run `GOTOOLCHAIN=local go test -race ./...` and
`GOTOOLCHAIN=local go vet ./...`. These tests use invented fixtures only.

Freeze a new contract before any additional official rendering:

```sh
uv run --frozen python -m otp_specialist.provider_template_expansion freeze --contract experiments/provider_templates_extension_v1.json --parent artifacts/provider-templates-v1
```

Commit the implementation and prospective contract, then collect once:

```sh
uv run --frozen python -m otp_specialist.provider_template_expansion collect --contract experiments/provider_templates_extension_v1.json --output artifacts/provider-templates-extension-v1
```

The collector checks both source closures and the sealed parent hashes before
and after. A private lexical duplicate audit reads both artifacts internally,
preserves the old rows unchanged, and records an ID-to-lineage mapping. Public
output contains only provenance, hashes and counts. No rendered email text,
injected values, annotations or predictions may be shared before the finalist is
frozen. Lexical similarity cannot certify semantic independence or absence of
pretraining exposure.

Appwrite, Cal.com and Vaultwarden remain deferred for this bounded collection.
They would add PHP setup, React workspace assembly, or a fresh Rust/Handlebars
runtime build respectively. This is a scope decision, not a claim that their
templates cannot be rendered faithfully.

# Sealed official-template collector

These small renderers execute pinned upstream template definitions without
rewriting their message prose. The prospective contract is
`../experiments/provider_templates_v1.json`; source retrieval metadata is in
`../evidence/official-otp-template-source-inventory-2026-09-19.json`.

The first collection attempts 11 prespecified templates across PocketBase,
Supabase Auth, Nhost and Logto. These are rendered software templates, not real
inbox messages. No model may inspect or evaluate the collection until the
finalist is frozen. Share only the generated metadata, never the sealed JSONL,
rendered messages, injected values, or per-case annotations.

## Native behavior retained

- PocketBase: Go AST extraction of original string constants and `EmailTemplate`
  fields, native string replacement, original HTML layout/content composition,
  and the application's explicit trusted-HTML conversion. Placeholder values are
  strings, so the upstream general-purpose `cast.ToString` adds no behavior here.
- Supabase Auth: original subject/body default objects and Go `html/template`
  for both fields, as in the pinned native cache implementation.
- Nhost: pinned `fasttemplate v1.2.2` with `${`/`}` delimiters; direct, nonrecursive
  substitutions with no HTML escaping; subject CR/LF removal. Missing template
  files fail instead of activating the application's different-family fallback.
- Logto: untouched default literal array and the original `getValue` and
  `replaceSendMessageHandlebars` function declarations. Node strips TypeScript
  types only; original JS performs interpolation. Original plain/HTML content
  types are preserved. This is not a Handlebars-library implementation.

The frozen installed Go/Node versions are recorded. In particular, the isolated
Logto runner uses Node's built-in TypeScript stripping, rather than building the
upstream monorepo with its TypeScript development dependency. The exact helper
source and Node version are hashed/recorded; no equivalence beyond this bounded
string-valued payload/template subset is claimed.

## Reproduction

The inventory cache contains exact-revision upstream files, including applicable
licenses. Every required URL and SHA256 is in the contract. Missing sources must
be retrieved from those exact URLs and match the hashes; they must not be replaced
with a current branch. All commands below run locally and send no email.

From the repository root, build the existing production normalizer entrypoint:

```sh
GOTOOLCHAIN=local go build -trimpath -o research/otp_specialist/artifacts/provider-otp-normalize ./cmd/otp-normalize
```

From `research/otp_specialist`, freeze a **new** contract before collecting:

```sh
uv run --frozen python -m otp_specialist.provider_template_collector freeze --contract experiments/provider_templates_v1.json --normalizer artifacts/provider-otp-normalize
```

Commit the contract and collector implementation before the official render.
The collector verifies runtime, source and normalizer hashes before and after
collection, preserves every prespecified attempt, and refuses existing outputs:

```sh
uv run --frozen python -m otp_specialist.provider_template_collector collect --contract experiments/provider_templates_v1.json --output artifacts/provider-templates-v1
```

Output is restricted to ignored `artifacts/`, with private file permissions.
`sealed.jsonl` contains source-exact Unicode annotations after Poste's actual
normalizer. `attempts.json` retains unsupported/failing selections without
replacement. A missing normalized credential is a failed attempt, never a
silently relabeled negative. `metadata.json` contains counts and hashes only.
Source files remain available in the pinned retrieval cache.

Every provider is initially one correlated lineage. Cross-provider exact masked
duplicates or word-5gram Jaccard similarity of at least 0.8 merge those groups.
Absence of such matches does not establish semantic independence or freedom from
pretraining contamination. Different injected values are not additional cases.

## Checks

Only invented fixtures are used by the tests:

```sh
uv run --frozen python -m unittest tests.test_provider_template_collector -v
cd renderers
GOTOOLCHAIN=local go test -race ./...
GOTOOLCHAIN=local go vet ./...
node --test logto.test.mjs
```

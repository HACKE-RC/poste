# Working on poste

- Keep development in this local Git repository. Commit completed, verified changes in focused commits with plain descriptive messages.
- Use the user's configured Git identity. Never add an assistant as commit author or co-author.
- Keep credentials, real email, cached attachments, local drafts, downloads, and generated binaries out of Git. Only synthetic demo assets and fixtures belong in the repository.
- Run checks appropriate to each change. For Go behavior changes, run `make test` (gofmt, `go test -race ./...`, `go vet ./...`) before committing. `make hooks` enforces this on every commit.
- Drafts: Enter must open only the draft identified by the selected row (provider ID, Poste operation ID, or a local record bound to that row). Never fall back to "some draft with a matching key"; an unmatched row refreshes instead. Tests must not pin a behavior that opens a different draft.
- Provider fakes do not prove provider behavior. After changing draft, Gmail, or Outlook code, run `make check-live-drafts` (read-only, real accounts); the pre-commit hook does this automatically when such files are staged.
- Do not publish or push the repository unless the user asks.

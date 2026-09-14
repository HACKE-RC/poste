# Working on poste

- Keep development in this local Git repository. Commit completed, verified changes in focused commits with plain descriptive messages.
- Use the user's configured Git identity. Never add an assistant as commit author or co-author.
- Keep credentials, real email, cached attachments, local drafts, downloads, and generated binaries out of Git. Only synthetic demo assets and fixtures belong in the repository.
- Run checks appropriate to each change. For Go behavior changes, use `go test -race ./...` and `go vet ./...` before committing.
- Do not publish or push the repository unless the user asks.

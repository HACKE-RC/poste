.PHONY: build test check-live-drafts hooks install update dist
build:
	go build -buildvcs=true -trimpath -ldflags='-s -w' -o poste .
test:
	@test -z "$$(gofmt -l cmd internal *.go)" || { gofmt -l cmd internal *.go; echo "gofmt needed"; exit 1; }
	go test -race ./...
	go vet ./...
POSTE_LIVE_DRAFT_ACCOUNTS ?= all
# Read-only draft invariants against every registered real account.
check-live-drafts:
	POSTE_LIVE_DRAFT_ACCOUNTS="$(POSTE_LIVE_DRAFT_ACCOUNTS)" go test ./internal/account -run TestLiveDraftInvariants -count=1 -v
# Versioned hooks: survive clones and apply to every contributor who runs this.
hooks:
	git config core.hooksPath scripts/hooks
install update:
	go run . --update --source "$(CURDIR)"
# Release archives and SHA256SUMS in dist/, as the release workflow publishes.
dist:
	scripts/dist.sh

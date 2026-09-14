.PHONY: build test install
build:
	go build -trimpath -ldflags='-s -w' -o poste .
test:
	go test -race ./...
	go vet ./...
install: build
	install -Dm755 poste $(HOME)/.local/bin/poste

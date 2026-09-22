.PHONY: build test install update
build:
	go build -buildvcs=true -trimpath -ldflags='-s -w' -o poste .
test:
	go test -race ./...
	go vet ./...
install update:
	go run . --update --source "$(CURDIR)"

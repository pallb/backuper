VERSION ?= 0.1.0
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build install test dist
build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o backuper .

install: build
	install -Dm755 backuper $(HOME)/.local/bin/backuper

test:
	go test ./...

# Static binaries for copying to other machines.
dist:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/backuper-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/backuper-linux-arm64 .

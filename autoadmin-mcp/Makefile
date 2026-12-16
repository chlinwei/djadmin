export CGO_ENABLED := 0

GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)
BIN ?= bin/autoadmin-mcp
ARGS ?=

.PHONY: all build test vet run

all: vet test build

build:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -buildvcs=false -trimpath -o "$(BIN)" ./cmd/autoadmin-mcp

test:
	go test ./...

vet:
	go vet ./...

run:
	go run ./cmd/autoadmin-mcp $(ARGS)

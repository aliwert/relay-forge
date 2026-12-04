VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X github.com/aliwert/relay-forge/internal/build.Version=$(VERSION) \
	-X github.com/aliwert/relay-forge/internal/build.Commit=$(COMMIT) \
	-X github.com/aliwert/relay-forge/internal/build.BuildTime=$(BUILD_TIME)

.PHONY: build test race vet fmt ci docker clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/relayforge ./cmd/relayforge

fmt:
	gofmt -w .

vet:
	go vet ./...

test:
	go test ./...

race:
	go test -race ./...

ci: vet test race
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" ./cmd/relayforge

docker:
	docker build \
		--build-arg VERSION=$(VERSION) \
		--build-arg COMMIT=$(COMMIT) \
		--build-arg BUILD_TIME=$(BUILD_TIME) \
		-t relayforge:$(VERSION) .

clean:
	rm -rf bin

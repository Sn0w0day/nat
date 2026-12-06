MODULE   := natunnel
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_TS ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS  := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.BuildTime=$(BUILD_TS)

.PHONY: all build server client cross test race vet fmt tidy clean certs

all: build
build: server client

server:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/natunnel-server ./cmd/server

client:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/natunnel-client ./cmd/client

cross:
	./scripts/build.sh

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

tidy:
	go mod tidy

clean:
	rm -rf dist

certs:
	mkdir -p examples/tls
	openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
		-keyout examples/tls/server.key -out examples/tls/server.crt \
		-subj "/CN=localhost" \
		-addext "subjectAltName=DNS:localhost,IP:127.0.0.1"

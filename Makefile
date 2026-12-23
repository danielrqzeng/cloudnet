export GOCACHE := $(CURDIR)/.gocache
export GOPATH := $(CURDIR)/.gopath
export GOMODCACHE := $(CURDIR)/.gomodcache
export GOBIN := $(CURDIR)/.bin

.PHONY: test race lint build build-all build-mgr build-proxy demo demo-reliable verify

test:
	go test ./...

race:
	go test -race ./...

lint:
	go vet ./...

build: build-all

build-all: build-mgr build-proxy

build-mgr:
	go build -o bin/cloudnet-mgr ./cmd/cloudnet-mgr

build-proxy:
	go build -o bin/cloudnet-proxy ./cmd/cloudnet-proxy

demo:
	bash scripts/demo.sh

demo-reliable:
	bash scripts/demo-reliable.sh

verify: lint test build demo demo-reliable

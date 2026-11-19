export GOCACHE := $(CURDIR)/.gocache
export GOPATH := $(CURDIR)/.gopath
export GOMODCACHE := $(CURDIR)/.gomodcache
export GOBIN := $(CURDIR)/.bin

.PHONY: test race lint build build-all build-cloudnet build-mgr build-proxy build-endpoint demo demo-reliable verify

test:
	go test ./...

race:
	go test -race ./...

lint:
	go vet ./...

build: build-all

build-all: build-cloudnet build-mgr build-proxy build-endpoint

build-cloudnet:
	go build -o bin/cloudnet ./cmd/cloudnet

build-mgr:
	go build -o bin/cloudnet-mgr ./cmd/cloudnet-mgr

build-proxy:
	go build -o bin/cloudnet-proxy ./cmd/cloudnet-proxy

build-endpoint:
	go build -o bin/cloudnet-endpoint ./cmd/cloudnet-endpoint

demo:
	bash scripts/demo.sh

demo-reliable:
	bash scripts/demo-reliable.sh

verify: lint test build demo demo-reliable

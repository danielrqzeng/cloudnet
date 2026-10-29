export GOCACHE := $(CURDIR)/.gocache
export GOPATH := $(CURDIR)/.gopath
export GOMODCACHE := $(CURDIR)/.gomodcache
export GOBIN := $(CURDIR)/.bin

.PHONY: proto test race lint build demo

proto:
	PATH="$(CURDIR)/.bin:$$PATH" .bin/buf generate

test:
	go test ./...

race:
	go test -race ./...

lint:
	go vet ./...

build:
	go build -o bin/cloudnet ./cmd/cloudnet

demo:
	bash scripts/demo.sh

export GOCACHE := $(CURDIR)/.gocache

.PHONY: proto test race lint build demo

proto:
	PATH="$$(go env GOPATH)/bin:$$PATH" buf generate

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

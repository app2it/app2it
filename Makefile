.PHONY: all build test clean run-control-plane run-git-server

all: build test

build:
	@mkdir -p bin
	go build -o bin/appit ./cmd/appit
	go build -o bin/control-plane ./cmd/control-plane
	go build -o bin/git-server ./cmd/git-server
	go build -o bin/host-config ./cmd/host-config

test:
	go test -v -race ./...

clean:
	rm -rf bin/

run-control-plane:
	go run ./cmd/control-plane

run-git-server:
	go run ./cmd/git-server

.PHONY: all build test web-build web-test sdk-test clean run-control-plane run-git-server

all: build test

web-build:
	npm --prefix web ci --ignore-scripts --no-audit --no-fund
	npm --prefix web run build

web-test: web-build
	npm --prefix web run test -- --run

sdk-test:
	npm --prefix sdk/node ci --ignore-scripts --no-audit --no-fund
	npm --prefix sdk/node test
	scripts/sdk-pack-check.sh

build: web-build
	@mkdir -p bin
	go build -o bin/appit ./cmd/appit
	go build -o bin/control-plane ./cmd/control-plane
	go build -o bin/git-server ./cmd/git-server
	go build -o bin/host-config ./cmd/host-config
	go build -o bin/build-agent ./cmd/build-agent
	go build -o bin/build-proxy ./cmd/build-proxy
	go build -o bin/console-test-server ./cmd/console-test-server

test: web-test sdk-test
	python3 -m unittest discover -s scripts -p 'test_*.py'
	scripts/test_ma5_live.sh
	cd web && npx tsc -p e2e-live/tsconfig.json
	go test -v -race ./...

clean:
	rm -rf bin/

run-control-plane: web-build
	go run ./cmd/control-plane

run-git-server:
	go run ./cmd/git-server

.PHONY: proof all build test terraform-test web-build web-test sdk-test installer-policies clean run-control-plane run-git-server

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
	scripts/sdk-python-test.sh

build: web-build
	@mkdir -p bin
	go build -o bin/app2it ./cmd/app2it
	go build -o bin/control-plane ./cmd/control-plane
	go build -o bin/git-server ./cmd/git-server
	go build -o bin/host-config ./cmd/host-config
	go build -o bin/build-agent ./cmd/build-agent
	go build -o bin/build-proxy ./cmd/build-proxy
	go build -o bin/console-test-server ./cmd/console-test-server

# Mocked, plan-only Terraform tests; they never call AWS.
terraform-test:
	terraform -chdir=infra/aws init -backend=false -input=false >/dev/null
	terraform -chdir=infra/aws test
	terraform -chdir=infra/bootstrap init -backend=false -input=false >/dev/null
	terraform -chdir=infra/bootstrap fmt -check -recursive
	terraform -chdir=infra/bootstrap validate
	terraform -chdir=infra/bootstrap test

# Proof (https://github.com/mirendev/proof) looks for locks, files and errors that
# code mishandles. It is a tool only: go.mod doesn't need it. Raise the version on
# purpose, after reading what changed, because new versions add findings.
PROOF_VERSION := v1.1.0
proof:
	GOBIN=$(CURDIR)/bin go install miren.dev/proof/cmd/proofvet@$(PROOF_VERSION)
	go vet -vettool=$(CURDIR)/bin/proofvet -release -locks -owner -fails -checked="$$(go list -m)/..." ./...

test: web-test sdk-test terraform-test
	python3 -m unittest discover -s scripts -p 'test_*.py'
	scripts/test_ma5_live.sh
	scripts/test_tf_bootstrap.sh
	scripts/test_configure.sh
	cd web && npx tsc -p e2e-live/tsconfig.json
	go test -v -race ./...

# The installer grant and boundaries for infra/bootstrap, for ENV=<env> on the
# command line only: an exported ENV must not select what gets replaced. --validate
# calls IAM Access Analyzer (read-only); VALIDATE=0 skips it for offline use. It
# generates into a new directory and swaps only on success, because the module
# refuses a leftover policy file and can't plan without its last good output.
VALIDATE ?= 1
POLICY_ENV := $(if $(filter command line,$(origin ENV)),$(ENV))
POLICY_DIR := infra/bootstrap/$(POLICY_ENV).installer-policies
POLICY_NEW := infra/bootstrap/.new.$(POLICY_ENV).installer-policies
installer-policies:
	@case "$(POLICY_ENV)" in ''|*[!a-z0-9-]*) echo "usage: make installer-policies ENV=<env>" >&2; exit 2 ;; esac
	rm -rf $(POLICY_NEW)
	python3 scripts/installer-policy.py --config infra/aws/$(POLICY_ENV).installer.json $(if $(filter 1,$(VALIDATE)),--validate )--out-dir $(POLICY_NEW)
	python3 scripts/boundary-policy.py --config infra/aws/$(POLICY_ENV).installer.json --out-dir $(POLICY_NEW)
	rm -rf $(POLICY_DIR)
	mv $(POLICY_NEW) $(POLICY_DIR)

clean:
	rm -rf bin/

run-control-plane: web-build
	go run ./cmd/control-plane

run-git-server:
	go run ./cmd/git-server

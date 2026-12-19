# Nice Day Cloud. Builders add their own targets in mk/<letter>.mk (docs/PLAN.md).
SHELL := /bin/sh
GO    ?= go
TF_DIRS := infra/aws infra/gcp infra/azure

# need,<tool>,<hint>: fail with an install hint when a tool is missing.
need = @command -v $(1) >/dev/null 2>&1 || { echo "missing $(1): $(2)"; exit 1; }

.PHONY: all test lint build tf-validate validate-deploy cfn-lint bicep-build db-check openapi-check

all: lint test build

test:
	$(GO) test -race ./...

lint:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	@if command -v staticcheck >/dev/null 2>&1; then staticcheck ./...; else echo "staticcheck not installed; skipped"; fi
	@if command -v govulncheck >/dev/null 2>&1; then govulncheck ./...; else echo "govulncheck not installed; skipped"; fi

build:
	CGO_ENABLED=0 $(GO) build -trimpath -o bin/cloud ./cmd/cloud

# Terraform: validate every infra dir that has .tf files, without a backend.
tf-validate:
	@for d in $(TF_DIRS); do \
	  if ls $$d/*.tf >/dev/null 2>&1; then \
	    command -v terraform >/dev/null 2>&1 || { echo "missing terraform: https://developer.hashicorp.com/terraform/install"; exit 1; }; \
	    echo "== $$d"; terraform -chdir=$$d init -backend=false -input=false >/dev/null && terraform -chdir=$$d validate || exit 1; \
	  else echo "== $$d: no .tf files yet"; fi; \
	done

# One-click deploy artifacts (owner: builder B).
validate-deploy: cfn-lint bicep-build
	@if [ -f deploy/gcp/deploy.sh ]; then \
	  command -v shellcheck >/dev/null 2>&1 || { echo "missing shellcheck"; exit 1; }; shellcheck deploy/gcp/deploy.sh; \
	else echo "deploy/gcp/deploy.sh: not yet"; fi
	@if [ -f deploy/compose/compose.yaml ]; then docker compose -f deploy/compose/compose.yaml config -q; \
	else echo "deploy/compose/compose.yaml: not yet"; fi

cfn-lint:
	@if [ -f deploy/aws/cloudformation.yaml ]; then \
	  command -v cfn-lint >/dev/null 2>&1 || { echo "missing cfn-lint: pip install cfn-lint"; exit 1; }; \
	  cfn-lint deploy/aws/cloudformation.yaml; \
	else echo "deploy/aws/cloudformation.yaml: not yet"; fi

# Compile Bicep and fail if the committed ARM JSON (used by Deploy to Azure) differs.
bicep-build:
	@if [ -f deploy/azure/main.bicep ]; then \
	  command -v az >/dev/null 2>&1 || { echo "missing az: https://learn.microsoft.com/cli/azure/install-azure-cli"; exit 1; }; \
	  az bicep build --file deploy/azure/main.bicep --outfile /tmp/azuredeploy.json && \
	  diff -q /tmp/azuredeploy.json deploy/azure/azuredeploy.json || { echo "azuredeploy.json is stale: run az bicep build"; exit 1; }; \
	else echo "deploy/azure/main.bicep: not yet"; fi

# Schema + RLS checks on a throwaway Postgres 16 (see scripts/db-check.sh).
db-check:
	$(call need,psql,install the PostgreSQL client)
	./scripts/db-check.sh

openapi-check:
	$(call need,npx,install Node.js)
	npx --yes @redocly/cli@1 lint api/openapi.yaml

-include mk/*.mk

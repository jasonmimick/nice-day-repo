# Builder B targets (platform: cloud adapters, deploy templates, Terraform). See docs/PLAN.md.
#
#   make b-validate     every deploy check below
#   make b-bicep        rebuild deploy/azure/azuredeploy.json with the pinned Bicep
#   make b-test-cloud   unit tests of internal/cloud (fakes, no cloud account)
#
# The committed azuredeploy.json embeds the Bicep version, so build it only with
# BICEP_VERSION (standalone `bicep` binary or `az bicep install --version`).
BICEP_VERSION ?= v0.38.33
BICEP         ?= bicep
TF            ?= $(shell command -v terraform 2>/dev/null || command -v tofu 2>/dev/null || echo terraform)

.PHONY: b-validate b-bicep b-bicep-check b-tf b-cfn b-sh b-compose b-test-cloud

b-validate: b-cfn b-bicep-check b-sh b-compose b-tf

b-test-cloud:
	$(GO) test -race -p 1 ./internal/cloud/...

b-cfn:
	$(call need,cfn-lint,pip install cfn-lint)
	cfn-lint deploy/aws/cloudformation.yaml

b-bicep:
	$(call need,$(BICEP),https://github.com/Azure/bicep/releases/tag/$(BICEP_VERSION))
	@$(BICEP) --version | grep -q "$(BICEP_VERSION:v%=%)" || { echo "need Bicep $(BICEP_VERSION), have: $$($(BICEP) --version)"; exit 1; }
	$(BICEP) build deploy/azure/main.bicep --outfile deploy/azure/azuredeploy.json

b-bicep-check:
	$(call need,$(BICEP),https://github.com/Azure/bicep/releases/tag/$(BICEP_VERSION))
	@$(BICEP) --version | grep -q "$(BICEP_VERSION:v%=%)" || { echo "need Bicep $(BICEP_VERSION), have: $$($(BICEP) --version)"; exit 1; }
	$(BICEP) lint deploy/azure/main.bicep
	$(BICEP) build deploy/azure/main.bicep --outfile /tmp/niceday-azuredeploy.json
	diff -q /tmp/niceday-azuredeploy.json deploy/azure/azuredeploy.json || { echo "azuredeploy.json is stale: make b-bicep"; exit 1; }

b-sh:
	$(call need,shellcheck,apt-get install shellcheck)
	shellcheck deploy/gcp/deploy.sh

b-compose:
	$(call need,docker,https://docs.docker.com/get-docker/)
	docker compose -f deploy/compose/compose.yaml config -q

b-tf:
	@for d in $(TF_DIRS); do \
	  echo "== $$d"; \
	  $(TF) -chdir=$$d fmt -check -recursive && \
	  $(TF) -chdir=$$d init -backend=false -input=false >/dev/null && \
	  $(TF) -chdir=$$d validate || exit 1; \
	done

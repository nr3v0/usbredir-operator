# usbredir-operator: USB devices of OpenShift nodes plugged into KubeVirt VMs.
REGISTRY ?= quay.io/nr3v0
TAG      ?= latest
IMG        ?= $(REGISTRY)/usbredir-operator:$(TAG)
PLUGIN_IMG ?= $(REGISTRY)/usbredir-console-plugin:$(TAG)
CONTROLLER_GEN ?= go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.20.0
ENGINE ?= podman

.PHONY: help
help: ## Show the targets
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z_-]+:.*##/ {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: generate
generate: ## Regenerate deepcopy code and CRDs from api/
	$(CONTROLLER_GEN) object paths=./api/...
	$(CONTROLLER_GEN) crd paths=./api/... output:crd:dir=config/crd

.PHONY: test
test: ## Go tests, vet, and the plugin's type check
	go vet ./...
	go test ./...
	cd console-plugin && npm ci --no-audit --no-fund && npm run typecheck

.PHONY: images
images: ## Build both images with $(ENGINE)
	$(ENGINE) build -t $(IMG) .
	$(ENGINE) build -t $(PLUGIN_IMG) console-plugin

.PHONY: push
push: ## Push both images
	$(ENGINE) push $(IMG)
	$(ENGINE) push $(PLUGIN_IMG)

.PHONY: deploy
deploy: ## Deploy with the images $(IMG) and $(PLUGIN_IMG), and turn the console plugin on
	oc kustomize config/default \
	  | sed -e 's|quay.io/nr3v0/usbredir-operator:latest|$(IMG)|' -e 's|quay.io/nr3v0/usbredir-console-plugin:latest|$(PLUGIN_IMG)|' \
	  | oc apply -f -
	hack/console-plugin.sh enable

.PHONY: undeploy
undeploy: ## Remove everything, including the CRDs and with them every USBRedirection
	hack/console-plugin.sh disable
	oc delete usbredirconfig cluster --ignore-not-found
	oc delete -k config/default --ignore-not-found

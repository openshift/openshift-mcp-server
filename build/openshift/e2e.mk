##@ OpenShift CI E2E Tests

.PHONY: e2e-ci-setup
e2e-ci-setup: helm kubectl ## Download tools needed for e2e tests (cluster is provided by ci-operator)

.PHONY: e2e-ci-test
e2e-ci-test: ## Run e2e tests against a CI-provisioned cluster
	KUBECONFIG=$(KUBECONFIG) \
	KUBECTL_PATH=$(KUBECTL) \
	HELM_PATH=$(HELM) \
	MCP_SERVER_IMAGE=$(MCP_SERVER_IMAGE) \
	CHART_PATH=$(shell pwd)/charts/kubernetes-mcp-server \
	go test -tags e2e -v -count=1 -timeout 20m ./test/e2e/ -skip '^TestObs[A-Z]' $(E2E_ARGS)

# Shared upstream TestObs* suites (test/e2e/obs_*, build tag e2e) run against a
# Helm-deployed server. Delegates to the upstream e2e-test-obs target so the go
# test invocation stays single-sourced upstream. Tool-call coverage overlaps the
# in-process suite in build/openshift/observability.mk, which additionally covers
# OpenShift Route discovery and in-process auth paths.
.PHONY: e2e-ci-test-obs
e2e-ci-test-obs: ## Run obs toolset e2e tests (TestObs*) against a CI-provisioned cluster
	$(MAKE) e2e-test-obs E2E_KUBECONFIG=$(KUBECONFIG) E2E_SERVER_IMAGE=$(MCP_SERVER_IMAGE)

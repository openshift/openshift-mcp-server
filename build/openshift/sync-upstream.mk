##@ Upstream Sync

UPSTREAM_REPO ?= containers/kubernetes-mcp-server
UPSTREAM_REMOTE ?= upstream
ORIGIN_REMOTE ?= origin
SYNC_BRANCH_NAME ?= upstream-sync
SYNC_BASE_BRANCH ?= main
OWNER_REPO ?=

export UPSTREAM_REPO UPSTREAM_REMOTE ORIGIN_REMOTE SYNC_BRANCH_NAME SYNC_BASE_BRANCH OWNER_REPO

.PHONY: downstream-autogenerate-content
downstream-autogenerate-content: ## Regenerate generated content for downstream syncs
	$(MAKE) tidy
	go mod vendor
	$(MAKE) update-readme-tools
	$(MAKE) test-update-snapshots

# Reads the two index stages of a still-unmerged go.mod and writes the
# resolved file. HEAD's go.mod is used only so the helper can compile; the
# worktree go.mod still has conflict markers and is not read.
.PHONY: reconcile-go-mod
reconcile-go-mod: ## Resolve a conflicted go.mod from both index stages
	set -eu; \
	dir=$$(mktemp -d); \
	trap 'rm -rf "$$dir"' EXIT; \
	git show :2:go.mod > "$$dir/down"; \
	git show :3:go.mod > "$$dir/up"; \
	git show HEAD:go.mod > "$$dir/build.mod"; \
	go build -mod=mod -modfile="$$dir/build.mod" -o "$$dir/syncgomod" ./hack/syncgomod.go; \
	( cd "$$dir" && ./syncgomod down up out ); \
	cp "$$dir/out" go.mod

.PHONY: sync-upstream-check
sync-upstream-check: ## Inspect upstream sync plan without publishing
	@bash hack/sync-upstream.sh plan

.PHONY: sync-upstream-pr
sync-upstream-pr: ## Create or update the upstream sync PR (requires gh CLI)
	@bash hack/sync-upstream.sh publish

.PHONY: check-upstream-sync-rules
check-upstream-sync-rules: ## Validate upstream-sync rules and fixture expectations
	@bash hack/sync-upstream.sh validate
	@bash hack/test-upstream-sync-rules.sh

# Eshu convenience targets. The canonical gates live in scripts/ (and CI under
# .github/workflows/); this Makefile only provides ergonomic entry points.
# Pin optional CGO builds (such as localgraph tree-sitter tests) to gnu17 so
# bundled C grammar headers compile cleanly on GCC 15 / glibc 2.43, which
# defaults to C23. Same rule as scripts/lib/cgo-cflags.sh: start from the
# caller's CGO_CFLAGS, then `go env CGO_CFLAGS`, then Go's -O2 -g default
# (setting the variable replaces it), and respect a caller's own -std=.
eshu_cgo_base := $(or $(CGO_CFLAGS),$(shell go env CGO_CFLAGS 2>/dev/null),-O2 -g)
ifeq (,$(findstring -std=,$(eshu_cgo_base)))
export CGO_CFLAGS := $(eshu_cgo_base) -std=gnu17
else
export CGO_CFLAGS := $(eshu_cgo_base)
endif

.PHONY: help verify git-base pre-push pre-pr pre-pr-full frontend-preflight security-preflight prove

help: ## List available targets
	@grep -hE '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "} {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

verify: ## Format, vet, and test changed Go packages (stamps HEAD when tree is clean)
	@bash scripts/dev/prepush-go-test.sh --with-fmt

git-base: ## Fetch origin/* base (default origin/main, via ESHU_PRE_PUSH_BASE) and print merge-base SHA with HEAD
	@set -e; base="$${ESHU_PRE_PUSH_BASE:-origin/main}"; \
		case "$$base" in origin/*) git fetch --quiet origin "$${base#origin/}" || exit $$? ;; esac; \
		git merge-base HEAD "$$base"

pre-push: ## Run the fast local floor (changed-package lint/build/vet/test/exactness) once per PR, before the push that opens it
	@bash scripts/dev/pre-push.sh

pre-pr: ## Run the local CI-mirror gate (lint/build/vet/test/exactness/race) for a package move or to reproduce a CI red; not part of promotion
	@bash scripts/dev/pre-pr.sh

pre-pr-full: ## Like pre-pr but with whole-module race and advisory gates for package moves
	@ESHU_PRE_PR_FULL_RACE=1 ESHU_PRE_PR_INCLUDE_ADVISORY=1 bash scripts/dev/pre-pr.sh

frontend-preflight: ## Run the selected frontend gates (typecheck/test/build/a11y/eslint/audit) for changed paths
	@bash scripts/dev/frontend-preflight.sh

security-preflight: ## Run the selected security gates (gosec/govulncheck/trivy-fs) for changed paths
	@bash scripts/dev/security-preflight.sh

prove: ## Run the credential-free Ifá conformance mirror (contract test/hermetic mirrors/coverage, plus the path-selected Docker matrix)
	@bash scripts/dev/prove.sh

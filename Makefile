VERSION_PKG := github.com/odyssey/agenc/internal/version

# Determine version from git state:
#   1. If HEAD is tagged AND working tree is clean → use the tag
#   2. If working tree is clean (no tag) → use the short commit hash
#   3. If working tree is dirty → use short commit hash + "-dirty"
GIT_DIRTY := $(shell git diff --quiet 2>/dev/null && echo clean || echo dirty)
GIT_HASH  := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
GIT_TAG   := $(shell git describe --tags --exact-match HEAD 2>/dev/null)

ifeq ($(GIT_DIRTY),clean)
  ifneq ($(GIT_TAG),)
    VERSION := $(GIT_TAG)
  else
    VERSION := $(GIT_HASH)
  endif
else
  VERSION := $(GIT_HASH)-dirty
endif

LDFLAGS := -X $(VERSION_PKG).Version=$(VERSION)

# The check target uses `set -o pipefail`, which dash does not support. Linux
# defaults /bin/sh to dash, so pin recipes to bash for macOS/Linux parity.
SHELL := /bin/bash

TEST_ENV_DIR := _test-env
BUILD_DIR    := _build

# _test-env is a symlink to a short physical directory, so the test server's
# unix socket ($AGENC_DIRPATH/server/server.sock) stays under macOS's 104-byte
# sun_path limit even from a deep checkout such as an AgenC mission clone
# (~/.agenc/missions/<uuid>/agent gave 105 bytes, so every e2e server call
# failed with "connect: invalid argument"). The agenc-test wrapper resolves the
# link with `pwd -P`, so AGENC_DIRPATH and the namespace hash are the physical
# path. The directory is keyed by checkout and still ends in /_test-env, so
# suffix checks in scripts/e2e-test.sh still hold.
TEST_ENV_PHYS_DIR := /private/tmp/agenc-$(shell printf '%s' '$(CURDIR)' | shasum -a 256 | cut -c1-8)/_test-env

# Build with exactly the Go version go.mod names, the same one CI's setup-go
# reads. A newer local Go (Homebrew's, say) otherwise changes lint results and
# breaks the pinned golangci-lint, which cannot read a newer standard library.
# The go command fetches and runs the named toolchain on first use.
export GOTOOLCHAIN := go$(shell awk '/^go /{print $$2; exit}' go.mod)

# Lint tool versions have exactly one home: here. `make check` installs these
# exact versions into $(TOOLS_DIR) and runs them from there, so a newer
# golangci-lint on PATH (Homebrew's, say) cannot fail the pre-commit hook on
# code nobody touched. CI runs the same `make check`, so it uses them too.
GOLANGCI_LINT_VERSION := v2.11.4
DEADCODE_VERSION      := v0.43.0
GOVULNCHECK_VERSION   := v1.11.0
TOOLS_DIR             := $(CURDIR)/$(BUILD_DIR)/tools/$(GOTOOLCHAIN)
GOLANGCI_LINT         := $(TOOLS_DIR)/golangci-lint-$(GOLANGCI_LINT_VERSION)/golangci-lint
DEADCODE              := $(TOOLS_DIR)/deadcode-$(DEADCODE_VERSION)/deadcode
GOVULNCHECK           := $(TOOLS_DIR)/govulncheck-$(GOVULNCHECK_VERSION)/govulncheck

# golangci-lint's cache is shared per user by default, and its entries carry the
# absolute paths of the checkout that wrote them. Another worktree at the same
# commit gets those entries back, cannot open the (possibly deleted) files to
# apply //nolint filtering, and fails on findings this checkout never had
# (KEV-340). So each checkout gets its own cache, keyed by its path so a moved
# checkout does not reuse its old entries either. Assigned with := rather than
# ?= so a shared GOLANGCI_LINT_CACHE in the environment cannot reopen the hole.
GOLANGCI_LINT_CACHE_DIR := $(CURDIR)/$(BUILD_DIR)/golangci-lint-cache/$(shell printf '%s' '$(CURDIR)' | shasum -a 256 | cut -c1-8)

# Minimum per-package test coverage percentage. Packages below this threshold
# cause `make check` to fail. Ratchet up over time as coverage improves.
# Target: 60%. Current codebase has packages as low as ~7%, so starting at 5%
# to establish the enforcement mechanism. Raise incrementally as tests are added.
COVERAGE_THRESHOLD := 5

# Packages excluded from coverage enforcement (one Go import-path grep pattern
# per line). Entry-point and code-generation packages that contain only a main()
# or are not meaningfully unit-testable belong here.
COVERAGE_EXCLUDE_PATTERNS := \
	github.com/odyssey/agenc$$ \
	/cmd/gendocs$$ \
	/cmd/genprime$$ \
	/internal/version$$

.PHONY: bin build check clean tools compile docs docs-serve docs-site e2e e2e-palette fmt genprime rex-smoke setup test test-env test-env-clean vulncheck

setup:
	@if git rev-parse --git-dir >/dev/null 2>&1; then \
		current=$$(git config core.hooksPath 2>/dev/null); \
		if [ "$$current" != ".githooks" ]; then \
			git config core.hooksPath .githooks && \
			echo "Git hooks configured (.githooks/)"; \
		fi; \
	fi

tools: $(GOLANGCI_LINT) $(DEADCODE)

$(GOLANGCI_LINT):
	@echo "Installing golangci-lint $(GOLANGCI_LINT_VERSION) into $(dir $@)..."
	@GOBIN="$(dir $@)" go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(DEADCODE):
	@echo "Installing deadcode $(DEADCODE_VERSION) into $(dir $@)..."
	@GOBIN="$(dir $@)" go install golang.org/x/tools/cmd/deadcode@$(DEADCODE_VERSION)

$(GOVULNCHECK):
	@echo "Installing govulncheck $(GOVULNCHECK_VERSION) into $(dir $@)..."
	@GOBIN="$(dir $@)" go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# Fails when agenc's code can reach a function with a known vulnerability, in a
# dependency or in the Go standard library. Kept out of `check`, which the
# pre-commit hook runs: it downloads the vulnerability database, and a newly
# published advisory would otherwise block every local commit. CI runs it on
# every pull request, on main, and weekly (.github/workflows/govulncheck.yml).
vulncheck: genprime $(GOVULNCHECK)
	@echo "Running govulncheck..."
	@# govulncheck runs `go list` from PATH. Point it, and GOROOT, at the toolchain
	@# GOTOOLCHAIN selects, or a newer go on PATH answers and the scan fails.
	@root="$$(go env GOROOT)"; GOROOT="$$root" PATH="$$root/bin:$$PATH" "$(GOVULNCHECK)" ./...
	@echo "✓ Vulncheck OK"

# Formats with the gofmt of the pinned toolchain, the one `make check` and CI use.
fmt:
	@"$$(go env GOROOT)/bin/gofmt" -w .

check: setup genprime tools
	@scripts/pre-commit-hook-test.sh
	@scripts/enable-git-hooks-test.sh
	@echo "Checking module tidiness..."
	@go mod tidy
	@dirty=$$(git diff -- go.mod go.sum); \
	untracked=$$(git ls-files --others --exclude-standard -- go.sum); \
	if [ -n "$$dirty" ] || [ -n "$$untracked" ]; then \
		echo "❌ go.mod or go.sum is not tidy:"; \
		if [ -n "$$dirty" ]; then echo "$$dirty"; fi; \
		if [ -n "$$untracked" ]; then echo "  New file: go.sum"; fi; \
		git checkout -- go.mod go.sum 2>/dev/null || true; \
		echo ""; \
		echo "Run: go mod tidy"; \
		exit 1; \
	fi
	@echo "✓ Modules OK"
	@echo "Checking code formatting..."
	@# gofmt's output changes between Go releases, so run the gofmt that ships
	@# with the toolchain GOTOOLCHAIN pins, never whichever gofmt is on PATH.
	@gofmt="$$(go env GOROOT)/bin/gofmt"; \
	if [ ! -x "$$gofmt" ]; then echo "❌ No gofmt at $$gofmt"; exit 1; fi; \
	unformatted=$$("$$gofmt" -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "❌ Files need formatting:"; \
		echo "$$unformatted"; \
		echo ""; \
		echo "Run: make fmt"; \
		exit 1; \
	fi
	@echo "✓ Formatting OK"
	@echo "Running go vet..."
	@go vet ./...
	@echo "✓ Vet OK"
	@echo "Running golangci-lint..."
	@mkdir -p "$(GOLANGCI_LINT_CACHE_DIR)"
	@GOLANGCI_LINT_CACHE="$(GOLANGCI_LINT_CACHE_DIR)" "$(GOLANGCI_LINT)" run ./...
	@echo "✓ Lint OK"
	@echo "Running deadcode analysis..."
	@output=$$("$(DEADCODE)" ./... 2>&1); \
	rc=$$?; \
	if [ "$$rc" -ne 0 ]; then \
		echo "❌ deadcode failed:"; \
		echo "$$output"; \
		exit 1; \
	fi; \
	if [ -n "$$output" ]; then \
		echo "⚠ Dead code found (informational — will become a hard error after cleanup):"; \
		echo "$$output"; \
	fi
	@echo "✓ Deadcode OK"
	@echo "Running tests with coverage..."
	@set -o pipefail; go test -race -coverprofile=coverage.out ./... 2>&1 | tee coverage-test.log
	@echo "✓ Tests passed"
	@echo "Checking per-package coverage (threshold: $(COVERAGE_THRESHOLD)%)..."
	@failed=0; \
	while IFS= read -r line; do \
		pkg=$$(echo "$$line" | awk '{for(i=1;i<=NF;i++) if($$i ~ /^github\.com\//) {print $$i; exit}}'); \
		if [ -z "$$pkg" ]; then continue; fi; \
		skip=0; \
		for pat in $(COVERAGE_EXCLUDE_PATTERNS); do \
			if echo "$$pkg" | grep -qE "$$pat"; then \
				skip=1; \
				break; \
			fi; \
		done; \
		if [ "$$skip" = "1" ]; then continue; fi; \
		if echo "$$line" | grep -q '\[no test files\]'; then \
			echo "  ✗ $$pkg: no test files"; \
			failed=1; \
			continue; \
		fi; \
		pct=$$(echo "$$line" | grep -oE '[0-9]+\.[0-9]+%' | tr -d '%'); \
		if [ -z "$$pct" ]; then continue; fi; \
		if [ "$$(echo "$$pct < $(COVERAGE_THRESHOLD)" | bc)" = "1" ]; then \
			echo "  ✗ $$pkg: $${pct}% < $(COVERAGE_THRESHOLD)%"; \
			failed=1; \
		fi; \
	done < coverage-test.log; \
	rm -f coverage.out coverage-test.log; \
	if [ "$$failed" = "1" ]; then \
		echo "❌ Some packages are below the $(COVERAGE_THRESHOLD)% coverage threshold"; \
		exit 1; \
	fi
	@echo "✓ Coverage OK"

compile:
	@echo "Building agenc..."
	@mkdir -p $(BUILD_DIR)
	@go build -ldflags "$(LDFLAGS)" -o $(BUILD_DIR)/agenc .
	@# Create wrapper script that sets test-env variables
	@printf '#!/usr/bin/env bash\nset -euo pipefail\nscript_dirpath="$$(cd "$$(dirname "$${0}")" && pwd -P)"\nexport AGENC_DIRPATH="$$(cd "$${script_dirpath}/../$(TEST_ENV_DIR)" 2>/dev/null && pwd -P || echo "$${script_dirpath}/../$(TEST_ENV_DIR)")"\nexport AGENC_TEST_ENV=1\nexport CLAUDE_CONFIG_DIR="$${AGENC_DIRPATH}/claude-config"\nexec "$${script_dirpath}/agenc" "$$@"\n' > $(BUILD_DIR)/agenc-test
	@chmod +x $(BUILD_DIR)/agenc-test
	@echo "✓ Build complete ($(BUILD_DIR)/agenc, $(BUILD_DIR)/agenc-test)"

bin: genprime compile

build: genprime docs setup check compile

docs: genprime
	go run ./cmd/gendocs

# Builds the documentation site into site/ from docs/ and zensical.toml, in a
# Python virtual environment kept inside the repo (.venv-docs/, git-ignored).
docs-site: .venv-docs/.installed
	.venv-docs/bin/zensical build --clean

# Serves the documentation site locally with live reload.
docs-serve: .venv-docs/.installed
	.venv-docs/bin/zensical serve

.venv-docs/.installed: requirements-docs.txt
	python3 -m venv .venv-docs
	.venv-docs/bin/pip install --quiet -r requirements-docs.txt
	@touch $@

genprime:
	@# Ensure embed placeholder exists before Go compilation (fresh checkout)
	@test -f internal/claudeconfig/prime_content.md || touch internal/claudeconfig/prime_content.md
	go run ./cmd/genprime

test: genprime
	@echo "Running tests with coverage..."
	@go test -race -cover ./...
	@echo "✓ Tests passed"

# The suite runs through scripts/e2e-env.sh, which unsets inherited AGENC_*,
# TMUX and REX_BLOCK variables, hides `rex` from PATH (opt in with E2E_REX_LIVE=1) and
# holds a per-checkout lock, so the result does not depend on the caller's
# shell. The lock sits beside the test environment, in the same per-checkout
# directory. Do not run e2e-unsandboxed directly: it inherits the raw environment.
e2e:
	@scripts/e2e-env-test.sh
	@E2E_LOCK_DIRPATH="$(dir $(TEST_ENV_PHYS_DIR))e2e.lock" scripts/e2e-env.sh $(MAKE) --no-print-directory e2e-unsandboxed

e2e-unsandboxed: bin test-env
	@scripts/e2e-test.sh; rc=$$?; scripts/e2e-palette-test.sh || rc=1; $(MAKE) test-env-clean; exit $$rc

# Drives the tmux palette on a private tmux server; needs tmux >= 3.3, fzf and sqlite3.
# Self-contained: it builds and tears down its own AgenC environment.
e2e-palette: bin
	@scripts/e2e-palette-test.sh

# Runs the Rex smoke test against a private, throwaway Rex server (never the
# developer's own); needs rex, jq, sqlite3 and perl. Tears the test env down.
rex-smoke: bin
	@scripts/rex-private-smoke.sh; rc=$$?; $(MAKE) test-env-clean; exit $$rc

test-env:
	@echo "Creating test environment at $(TEST_ENV_DIR)/ (-> $(TEST_ENV_PHYS_DIR))..."
	@if [ -d "$(TEST_ENV_DIR)" ] && [ ! -L "$(TEST_ENV_DIR)" ]; then \
		echo "  ✗ $(TEST_ENV_DIR)/ is a real directory from the older layout; run 'make test-env-clean' first"; exit 1; \
	fi
	@mkdir -p "$(TEST_ENV_PHYS_DIR)"
	@ln -sfn "$(TEST_ENV_PHYS_DIR)" $(TEST_ENV_DIR)
	@mkdir -p $(TEST_ENV_DIR)/config
	@cd $(TEST_ENV_DIR)/config && git init --quiet 2>/dev/null || true
	@mkdir -p $(TEST_ENV_DIR)/claude-config
	@# Copy OAuth token from the real installation so missions can authenticate
	@real_token="$${HOME}/.agenc/cache/oauth-token"; \
	if [ -f "$${real_token}" ]; then \
		mkdir -p $(TEST_ENV_DIR)/cache; \
		cp "$${real_token}" $(TEST_ENV_DIR)/cache/oauth-token; \
		echo "  Copied OAuth token from ~/.agenc"; \
	else \
		echo "  ⚠ No OAuth token found at ~/.agenc/cache/oauth-token — missions will prompt for auth"; \
	fi
	@# Write namespace hash so agents know their isolated namespace
	@test_env_abs="$$(cd "$(CURDIR)/$(TEST_ENV_DIR)" && pwd -P)"; \
	ns_hash=$$(printf '%s' "$${test_env_abs}" | shasum -a 256 | cut -c1-8); \
	echo "$${ns_hash}" > $(TEST_ENV_DIR)/namespace; \
	echo "  Namespace: agenc-$${ns_hash}"
	@echo "✓ Test environment ready"
	@echo "  Run with: $(BUILD_DIR)/agenc-test"

test-env-clean:
	@echo "Tearing down test environment..."
	@# Stop the server: prefer agenc-test binary, fall back to direct PID kill
	@if [ -x "$(BUILD_DIR)/agenc-test" ] && [ -f "$(TEST_ENV_DIR)/server/server.pid" ]; then \
		"$(BUILD_DIR)/agenc-test" server stop 2>/dev/null || true; \
	elif [ -f "$(TEST_ENV_DIR)/server/server.pid" ]; then \
		pid=$$(cat "$(TEST_ENV_DIR)/server/server.pid" 2>/dev/null); \
		if [ -n "$${pid}" ] && kill -0 "$${pid}" 2>/dev/null; then \
			kill "$${pid}" 2>/dev/null || true; \
			echo "  Killed server process $${pid} (binary not available for graceful stop)"; \
		fi; \
	fi
	@# Kill namespaced tmux sessions (agenc-HASH and agenc-HASH-pool).
	@# Read the hash from the namespace file if available, otherwise compute it.
	@if [ -f "$(TEST_ENV_DIR)/namespace" ]; then \
		pool_hash=$$(cat "$(TEST_ENV_DIR)/namespace"); \
	else \
		test_env_abs="$$(cd "$(CURDIR)/$(TEST_ENV_DIR)" 2>/dev/null && pwd -P || echo "$(TEST_ENV_PHYS_DIR)")"; \
		pool_hash=$$(printf '%s' "$${test_env_abs}" | shasum -a 256 | cut -c1-8); \
	fi; \
	tmux kill-session -t "=agenc-$${pool_hash}" 2>/dev/null || true; \
	tmux kill-session -t "=agenc-$${pool_hash}-pool" 2>/dev/null || true
	@# Remove the physical directory (its path is fixed by this Makefile, never
	@# read from the link), then the link, or an older real _test-env/ directory.
	@rm -rf "$(TEST_ENV_PHYS_DIR)"
	@rmdir "$(dir $(TEST_ENV_PHYS_DIR))" 2>/dev/null || true
	@rm -rf $(TEST_ENV_DIR)
	@echo "✓ Test environment removed"

clean:
	rm -rf $(BUILD_DIR)

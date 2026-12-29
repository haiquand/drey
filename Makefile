.PHONY: test smoke-test e2e-test dev-server build-server build-agent build-desktop build-all web-test web-check web-build docker-smoke check-arch check-contracts check-version-sync verify-changed verify clean

BIN_DIR ?= bin
SKIP_BUILD ?= 0

test:
	CGO_ENABLED=1 go test -race -timeout 15m ./...

# Black-box smoke suite (issue #60). It drives the compiled bin/drey-server over
# HTTP and cross-checks the resulting restic repository with the real CLI, so the
# web assets and the server binary must be rebuilt before the test runs. Pass
# SKIP_BUILD=1 when the caller has already built web assets, server, and agent
# (for example in CI or verify scripts running smoke and e2e back to back).
smoke-test:
ifeq ($(SKIP_BUILD),1)
	@echo "smoke-test: SKIP_BUILD=1 (reusing existing web assets and binaries)"
else
	$(MAKE) web-build
	$(MAKE) build-server
	$(MAKE) build-agent
endif
	# Run through `mise exec` so the real mise-installed restic binary (not the
	# shim) is on PATH; the smoke harness isolates HOME, which would otherwise
	# make the shim re-install restic and pollute its JSON output.
	CGO_ENABLED=1 mise exec -- go test -v -tags=smoke ./test/smoke/...

# Playwright golden-path suite (issue #61). The browser tests drive the real
# compiled server and web assets against temporary data directories. Pass
# SKIP_BUILD=1 when web assets and bin/drey-server are already up to date.
e2e-test:
ifeq ($(SKIP_BUILD),1)
	@echo "e2e-test: SKIP_BUILD=1 (reusing existing web assets and server binary)"
else
	$(MAKE) web-build
	$(MAKE) build-server
endif
	mise exec -- pnpm --dir web e2e

build-server:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/drey-server ./cmd/server

# Developer entrypoint: same server as the release build, but debug logging.
dev-server: build-server
	$(BIN_DIR)/drey-server server --log-level debug

build-agent:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/drey-agent ./cmd/agent

build-desktop:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/drey-desktop ./cmd/desktop

build-all: build-server build-agent build-desktop

web-test:
	mise exec -- pnpm --dir web test

web-check:
	mise exec -- pnpm --dir web check

web-build:
	mise exec -- pnpm --dir web build

# Black-box container smoke: builds Dockerfile.server and Dockerfile.agent for
# the local architecture (override with PLATFORM=linux/arm64), runs real
# containers and verifies HEALTHCHECK, pinned tool versions and agent minimalism.
docker-smoke:
	./scripts/docker-smoke.sh

check-version-sync:
	./scripts/check-version-sync.sh

verify-changed:
	./scripts/verify-changed.sh

verify:
	./scripts/verify-changed.sh --full

# --- Architecture guards (issue #3) ----------------------------------------
# A forbidden import can hide behind a build tag (`//go:build windows`), only
# exist inside a `_test.go` file, or only be reachable for a non-host GOOS or
# GOARCH. The entrypoint and core scans therefore run over the full target
# matrix and over both the plain and the `-test` package variants.
ARCH_GOOS ?= linux windows darwin
ARCH_GOARCH ?= amd64 arm64
ARCH_ENTRYPOINTS ?= ./cmd/desktop ./cmd/agent
# Patterns are POSIX EREs matched against `go list` output: space-separated
# lists, one ERE per word, so each is handed to `grep -E` on its own.
ARCH_ENTRYPOINT_FORBIDDEN ?= ^github\.com/haiquand/drey/internal/restserver(/|$$)
ARCH_AGENT_FORBIDDEN ?= ^github\.com/haiquand/drey/internal/(restserver|store|api|assets)(/|$$)
# `internal/core` must stay a pure domain layer: no HTTP routers, no WebSocket
# transport, no desktop/Wails shell, no restserver (patterns cover subpackages).
ARCH_CORE_FORBIDDEN ?= ^net/http(/|$$)
ARCH_CORE_FORBIDDEN += ^golang\.org/x/net/websocket(/|$$)
ARCH_CORE_FORBIDDEN += ^github\.com/(go-chi/chi|gin-gonic/gin|labstack/echo|gofiber/fiber|gorilla/(mux|websocket)|julienschmidt/httprouter|valyala/fasthttp|fasthttp/websocket|lxzan/gws|olahol/melody|coder/websocket|nhooyr\.io/websocket|gobwas/ws|wailsapp/wails|haiquand/drey/internal/restserver)(/|$$)

# Fails loudly if a forbidden dependency is found OR if `go list` itself errors
# (a bare `! go list ... | grep -q ...` would silently pass on go list failure).
check-arch:
	@set -eu; set -f; \
	entrypoint_patterns='$(ARCH_ENTRYPOINT_FORBIDDEN)'; \
	agent_patterns='$(ARCH_AGENT_FORBIDDEN)'; \
	core_patterns='$(ARCH_CORE_FORBIDDEN)'; \
	check_forbidden() { \
		kind="$$1"; deps="$$2"; patterns="$$3"; goos="$$4"; goarch="$$5"; mode="$$6"; \
		for pat in $$patterns; do \
			if printf '%s\n' "$$deps" | grep -Eq "$$pat"; then \
				echo "check-arch: FAIL: forbidden dependency in $$kind (GOOS=$$goos GOARCH=$$goarch, $$mode)"; \
				printf '%s\n' "$$deps" | grep -E "$$pat" | sort -u | sed 's/^/  offending: /'; \
				exit 1; \
			fi; \
		done; \
	}; \
	for goos in $(ARCH_GOOS); do \
		for goarch in $(ARCH_GOARCH); do \
			for variant in '' '-test'; do \
				case $$variant in \
					'') mode=packages ;; \
					*) mode=packages+test-binaries ;; \
				esac; \
				entrypoint_deps="$$(GOOS=$$goos GOARCH=$$goarch go list $$variant -f '{{join .Deps "\n"}}' $(ARCH_ENTRYPOINTS))"; \
				check_forbidden entrypoints "$$entrypoint_deps" "$$entrypoint_patterns" "$$goos" "$$goarch" "$$mode"; \
				agent_deps="$$(GOOS=$$goos GOARCH=$$goarch go list $$variant -f '{{join .Deps "\n"}}' ./cmd/agent)"; \
				check_forbidden 'cmd/agent' "$$agent_deps" "$$agent_patterns" "$$goos" "$$goarch" "$$mode"; \
				core_deps="$$(GOOS=$$goos GOARCH=$$goarch go list $$variant -deps -f '{{join .Deps "\n"}}' ./internal/core/...)"; \
				check_forbidden 'internal/core' "$$core_deps" "$$core_patterns" "$$goos" "$$goarch" "$$mode"; \
			done; \
		done; \
	done; \
	echo "check-arch: OK (entrypoints isolated from internal/restserver; cmd/agent isolated from store/api/assets; internal/core pure; GOOS=$(ARCH_GOOS) GOARCH=$(ARCH_GOARCH), incl. test binaries)"

# --- Contract consistency gate (issue #77) --------------------------------
# Regenerates the Huma OpenAPI document and the generated TypeScript schema,
# then compares them against the checked-in files. The originals are backed up
# and restored so a failing check never leaves the working tree mutated.
check-contracts:
	@set -eu; \
	tmp="$$(mktemp -d)"; \
	backup_openapi="$$tmp/openapi.json"; \
	backup_schema="$$tmp/schema.d.ts"; \
	cp internal/api/openapi.json "$$backup_openapi"; \
	cp web/src/lib/api/schema.d.ts "$$backup_schema"; \
	restore() { \
		cp "$$backup_openapi" internal/api/openapi.json; \
		cp "$$backup_schema" web/src/lib/api/schema.d.ts; \
		rm -rf "$$tmp"; \
	}; \
	trap restore EXIT INT TERM; \
	UPDATE_OPENAPI=1 go test -count=1 -run '^TestOpenAPISpec$$' ./internal/api >/dev/null; \
	mise exec -- pnpm --dir web run api:gen >/dev/null; \
	status=0; \
	if ! cmp -s "$$backup_openapi" internal/api/openapi.json; then \
		echo "check-contracts: FAIL: internal/api/openapi.json is out of date"; \
		diff -u "$$backup_openapi" internal/api/openapi.json || true; \
		status=1; \
	fi; \
	if ! cmp -s "$$backup_schema" web/src/lib/api/schema.d.ts; then \
		echo "check-contracts: FAIL: web/src/lib/api/schema.d.ts is out of date"; \
		diff -u "$$backup_schema" web/src/lib/api/schema.d.ts || true; \
		status=1; \
	fi; \
	if [ "$$status" -ne 0 ]; then \
		echo "check-contracts: regenerate with: UPDATE_OPENAPI=1 go test -run TestOpenAPISpec ./internal/api && mise exec -- pnpm --dir web run api:gen"; \
		exit "$$status"; \
	fi; \
	echo "check-contracts: OK (internal/api/openapi.json and web/src/lib/api/schema.d.ts match current code)"

clean:
	rm -rf $(BIN_DIR)
	rm -rf internal/assets/dist/*
	mkdir -p internal/assets/dist
	touch internal/assets/dist/.gitkeep

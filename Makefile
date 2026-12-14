.PHONY: test smoke-test e2e-test dev-server build-server build-agent build-desktop build-all web-test web-check web-build check-arch clean

BIN_DIR ?= bin

test:
	CGO_ENABLED=1 go test -race ./...

# Black-box smoke suite (issue #60). It drives the compiled bin/drey-server over
# HTTP and cross-checks the resulting restic repository with the real CLI, so the
# web assets and the server binary must be rebuilt before the test runs. The
# build steps are recursive make invocations to keep their order deterministic
# even under `make -j`.
smoke-test:
	$(MAKE) web-build
	$(MAKE) build-server
	CGO_ENABLED=1 go test -v -tags=smoke ./test/smoke/...

# Playwright golden-path suite (issue #61). The browser tests drive the real
# compiled server and web assets against temporary data directories.
e2e-test:
	$(MAKE) web-build
	$(MAKE) build-server
	mise exec -- pnpm --dir web e2e

build-server:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/drey-server ./cmd/server

# Developer entrypoint: same server as the release build, but debug logging.
dev-server: build-server
	$(BIN_DIR)/drey-server --log-level debug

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
				core_deps="$$(GOOS=$$goos GOARCH=$$goarch go list $$variant -deps -f '{{join .Deps "\n"}}' ./internal/core/...)"; \
				check_forbidden 'internal/core' "$$core_deps" "$$core_patterns" "$$goos" "$$goarch" "$$mode"; \
			done; \
		done; \
	done; \
	echo "check-arch: OK (entrypoints isolated from internal/restserver; internal/core pure; GOOS=$(ARCH_GOOS) GOARCH=$(ARCH_GOARCH), incl. test binaries)"

clean:
	rm -rf $(BIN_DIR)
	rm -rf internal/assets/dist/*
	mkdir -p internal/assets/dist
	touch internal/assets/dist/.gitkeep

.PHONY: test build-server build-agent build-desktop build-all web-check web-build check-arch clean

BIN_DIR ?= bin

test:
	go test -race ./...

build-server:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/drey-server ./cmd/server

build-agent:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/drey-agent ./cmd/agent

build-desktop:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/drey-desktop ./cmd/desktop

build-all: build-server build-agent build-desktop

web-check:
	mise exec -- pnpm --dir web check

web-build:
	mise exec -- pnpm --dir web build

# --- Architecture guards (issue #3) ----------------------------------------
# A forbidden import can hide behind a build tag (`//go:build windows`) or only
# exist inside a `_test.go` file, so the entrypoint scan runs over the target
# GOOS matrix and over both the plain and the `-test` package variants.
ARCH_GOOS ?= linux windows darwin
ARCH_ENTRYPOINTS ?= ./cmd/desktop ./cmd/agent
# Patterns are POSIX EREs matched against `go list` output: space-separated
# lists, one ERE per word, so each is handed to `grep -E` on its own.
ARCH_ENTRYPOINT_FORBIDDEN ?= ^github\.com/haiquand/drey/internal/restserver(/|$$)
# `internal/core` must stay a pure domain layer: no HTTP routers, no WebSocket
# transport, no desktop/Wails shell, no restserver (patterns cover subpackages).
ARCH_CORE_FORBIDDEN ?= ^net/http(/|$$)
ARCH_CORE_FORBIDDEN += ^github\.com/(go-chi/chi|gin-gonic/gin|labstack/echo|gofiber/fiber|gorilla/websocket|coder/websocket|nhooyr\.io/websocket|gobwas/ws|wailsapp/wails|haiquand/drey/internal/restserver)(/|$$)

# Fails loudly if a forbidden dependency is found OR if `go list` itself errors
# (a bare `! go list ... | grep -q ...` would silently pass on go list failure).
check-arch:
	@set -eu; set -f; \
	entrypoint_patterns='$(ARCH_ENTRYPOINT_FORBIDDEN)'; \
	core_patterns='$(ARCH_CORE_FORBIDDEN)'; \
	for goos in $(ARCH_GOOS); do \
		for variant in '' '-test'; do \
			case $$variant in \
				'') mode=packages ;; \
				*) mode=packages+test-binaries ;; \
			esac; \
			deps="$$(GOOS=$$goos go list $$variant -f '{{join .Deps "\n"}}' $(ARCH_ENTRYPOINTS))"; \
			for pat in $$entrypoint_patterns; do \
				if printf '%s\n' "$$deps" | grep -Eq "$$pat"; then \
					echo "check-arch: FAIL: forbidden dependency in entrypoints (GOOS=$$goos, $$mode)"; \
					printf '%s\n' "$$deps" | grep -E "$$pat" | sort -u | sed 's/^/  offending: /'; \
					exit 1; \
				fi; \
			done; \
		done; \
	done; \
	core_deps="$$(go list -deps ./internal/core)"; \
	for pat in $$core_patterns; do \
		if printf '%s\n' "$$core_deps" | grep -Eq "$$pat"; then \
			echo 'check-arch: FAIL: internal/core is not pure'; \
			printf '%s\n' "$$core_deps" | grep -E "$$pat" | sort -u | sed 's/^/  offending: /'; \
			exit 1; \
		fi; \
	done; \
	echo "check-arch: OK (entrypoints isolated from internal/restserver on GOOS=$(ARCH_GOOS), incl. test binaries; internal/core pure)"

clean:
	rm -rf $(BIN_DIR) internal/assets/dist

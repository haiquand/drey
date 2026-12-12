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

# Fails loudly if a forbidden dependency is found OR if go list itself errors
# (a bare `! go list ... | grep -q ...` would silently pass on go list failure).
check-arch:
	@set -e; \
	deps="$$(go list -f '{{join .Deps "\n"}}' ./cmd/desktop ./cmd/agent)"; \
	if printf '%s\n' "$$deps" | grep -q 'github.com/haiquand/drey/internal/restserver'; then \
		echo 'check-arch: FAIL: cmd/desktop or cmd/agent imports internal/restserver'; \
		exit 1; \
	fi; \
	echo 'check-arch: OK (entrypoints are isolated from internal/restserver)'

clean:
	rm -rf $(BIN_DIR) internal/assets/dist

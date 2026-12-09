GO ?= go
UV ?= uv
BIN := bin/discord-bridge
PREFIX ?= $(HOME)/.local
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build install run mcp test lint fmt clean

build:
	cd discord-bridge && CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o ../$(BIN) .

install: build
	install -d $(DESTDIR)$(PREFIX)/bin
	install -m 0755 $(BIN) $(DESTDIR)$(PREFIX)/bin/discord-bridge

run: build
	./$(BIN)

mcp:
	cd discord-mcp-server && $(UV) run discord-mcp-server

test:
	cd discord-bridge && $(GO) test ./...
	cd discord-mcp-server && $(UV) run pytest

lint:
	@cd discord-bridge && test -z "$$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }
	cd discord-bridge && $(GO) vet ./...
	cd discord-mcp-server && $(UV) run ruff check .
	cd discord-mcp-server && $(UV) run ruff format --check .

fmt:
	cd discord-bridge && gofmt -w .
	cd discord-mcp-server && $(UV) run ruff format .

clean:
	rm -rf bin

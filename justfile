# lazyadb task runner. Run `just` with no arguments to see this list.

set shell := ["bash", "-euo", "pipefail", "-c"]

bin := justfile_directory() / "lazyadb"

# List available recipes.
default:
    @just --list

# Build the lazyadb binary into the repo root.
build:
    go build -o {{bin}} ./cmd/lazyadb

# Build (if needed) and launch the TUI.
run: build
    {{bin}}

# Run the unit tests.
test:
    go test ./...

# Vet, format-check, and lint. golangci-lint findings fail the recipe when it
# is installed; CI always runs it.
lint:
    go vet ./...
    test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
    if command -v golangci-lint >/dev/null; then golangci-lint run; else echo "golangci-lint not installed; skipped (CI runs it)"; fi

# Everything CI runs.
check: lint test

# Run every fuzz target for `time` each (Go fuzzes one target at a time).
fuzz time="30s":
    for pkg in ./internal/adb ./internal/collate ./internal/fleet ./internal/groups ./internal/known ./internal/logbuf ./internal/mcp ./internal/propdiff ./internal/ui; do \
        for t in $(go test "$pkg" -list '^Fuzz' | grep '^Fuzz'); do \
            echo "== $pkg $t"; go test "$pkg" -run '^$' -fuzz "^$t\$" -fuzztime {{time}}; \
        done; \
    done

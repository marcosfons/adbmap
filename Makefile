# adbmap: one Go binary. `make install` builds it here and links it into ~/.local/bin, so a later
# `make` updates the installed command in place.
PREFIX ?= $(HOME)/.local
BIN := $(PREFIX)/bin

.PHONY: build install uninstall test check leaks deps

build:              ## build ./adbmap (stripped)
	@go build -trimpath -ldflags "-s -w" -o adbmap .

install: build      ## link ./adbmap into $(BIN) (default ~/.local/bin)
	@mkdir -p "$(BIN)"
	@ln -sfn "$(CURDIR)/adbmap" "$(BIN)/adbmap"
	@echo "installed $(BIN)/adbmap -> $(CURDIR)/adbmap"

uninstall:          ## remove the link (cache in ~/.cache/adbmap, state in ~/.local/state/adbmap)
	@rm -f "$(BIN)/adbmap"

test:               ## unit tests
	@go test ./...

check: leaks        ## formatting, vet, tests and the leak check: run before every commit
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "gofmt needed"; exit 1; }
	@go vet ./...
	@go test ./...

# The patterns are private (private/ is gitignored); without the file there is nothing to check.
leaks:              ## refuse private names in files, untracked ones included, and commit messages
	@test -f private/leaks.txt || exit 0; \
	pat=$$(grep -vE '^[[:space:]]*(#|$$)' private/leaks.txt | paste -sd'|' -); \
	files=$$(git grep --untracked -nIiE "$$pat" -- . ':!private' | cut -c1-160); \
	msgs=$$(git log --all --format='%h %B' 2>/dev/null | grep -iE "$$pat" | cut -c1-160); \
	test -z "$$files$$msgs" || { echo "private names (private/leaks.txt) found:"; echo "$$files"; echo "$$msgs"; exit 1; }

deps:               ## direct dependencies with a newer release (keep this list empty)
	@go list -m -u -f '{{if and (not .Indirect) .Update}}{{.Path}} {{.Version}} -> {{.Update.Version}}{{end}}' all

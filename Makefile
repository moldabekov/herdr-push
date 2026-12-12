# herdr-push: build, check, install.
#
#   make           build ./herdr-push for this machine
#   make help      list the targets
#
# Works with GNU Make 3.81, the one macOS ships.

BINARY    := herdr-push
GO        ?= go
BINDIR    ?= $(HOME)/.local/bin
DIST      ?= dist
PLATFORMS ?= darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64

# What `herdr-push version` prints. Left empty, the Go toolchain stamps the
# binary from git: the tag when the tree is at one, else a pseudo-version that
# names the commit, with +dirty for changes that are not committed. Without
# git, as in an unpacked source archive, the binary says "dev".
VERSION ?=

# PACK=1 makes `make dist` pack the Linux binaries with upx: about 60% smaller
# on disk, unpacked into memory at every start. Not for macOS, where a packed
# binary is killed when it starts.
PACK ?=

# -s leaves out the symbol table and -w the DWARF debug data: about a third of
# the binary. -trimpath and -buildid= keep the paths of the machine that built
# it and a random id out of it, so the same source gives the same bytes.
# CGO_ENABLED=0 makes a static binary that needs no C library where it runs.
LDFLAGS := -s -w -buildid=
ifneq ($(strip $(VERSION)),)
LDFLAGS += -X main.version=$(VERSION)
endif
BUILD := CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)'

.DEFAULT_GOAL := build
.PHONY: build install dist notes release test race cover vet fmt fmt-check tidy licenses licenses-check check vuln clean help

build: ## build ./herdr-push for this machine, stripped and static
	$(BUILD) -o $(BINARY) .

# Built beside its place and moved there in one step: a herdr-push that runs
# from that path keeps running the old binary until it is started again.
install: ## build into BINDIR (default ~/.local/bin)
	@mkdir -p $(BINDIR)
	$(BUILD) -o $(BINDIR)/.$(BINARY).new .
	@mv -f $(BINDIR)/.$(BINARY).new $(BINDIR)/$(BINARY)
	@echo "installed $(BINDIR)/$(BINARY): $$($(BINDIR)/$(BINARY) version)"
	@echo "a herdr-push that already runs keeps the old build until you start it again"

dist: ## build every platform into dist/, with checksums
	@mkdir -p $(DIST)
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; \
		if [ "$$os" = windows ]; then ext=.exe; fi; \
		out=$(DIST)/$(BINARY)-$$os-$$arch$$ext; \
		echo "  $$out"; \
		GOOS=$$os GOARCH=$$arch $(BUILD) -o $$out .; \
		if [ -n "$(PACK)" ] && [ "$$os" = linux ]; then upx --best -q $$out >/dev/null; fi; \
	done
	@cd $(DIST) && { sha256sum $(BINARY)-* 2>/dev/null || shasum -a 256 $(BINARY)-*; } > checksums.txt
	@echo "  $(DIST)/checksums.txt"

# The tag of HEAD, for notes and release; TAG=v0.X.Y names one before it is made.
TAG ?=

notes: ## print the notes of the release: the section of CHANGELOG.md for TAG, or the tag at HEAD
	@tag="$(TAG)"; [ -n "$$tag" ] || tag=$$(git describe --tags --exact-match 2>/dev/null) || { echo "HEAD has no tag; name one with TAG=" >&2; exit 1; }; \
	sh scripts/notes.sh "$$tag"

# The notes go through a file outside the tree: GoReleaser refuses a tree
# with a file that is not committed.
release: ## publish the tag at HEAD with GoReleaser, see RELEASING.md
	@tag=$$(git describe --tags --exact-match 2>/dev/null) || { echo "HEAD has no tag" >&2; exit 1; }; \
	notes=$$(mktemp); trap 'rm -f "$$notes"' EXIT; \
	sh scripts/notes.sh "$$tag" > "$$notes" || exit 1; \
	goreleaser release --clean --release-notes "$$notes" $(RELEASE_FLAGS)

test: ## run the tests
	$(GO) test ./...

race: ## run the tests with the race detector
	$(GO) test -race ./...

cover: ## run the tests and print the coverage of every package
	$(GO) test -cover ./...

vet: ## go vet
	$(GO) vet ./...

fmt: ## format the source
	gofmt -l -w .

fmt-check: ## fail when a file is not formatted
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "not formatted:"; echo "$$out"; exit 1; fi

tidy: ## tidy go.mod and check the modules against go.sum
	$(GO) mod tidy
	$(GO) mod verify

# THIRD_PARTY_LICENSES holds the licences of the code that the binaries of
# every platform in PLATFORMS hold beside our own.
licenses: ## write THIRD_PARTY_LICENSES
	@sh scripts/licenses.sh $(PLATFORMS) > THIRD_PARTY_LICENSES.new
	@mv -f THIRD_PARTY_LICENSES.new THIRD_PARTY_LICENSES

licenses-check: ## fail when THIRD_PARTY_LICENSES is not what make licenses writes
	@out=$$(mktemp); trap 'rm -f "$$out"' EXIT; \
	sh scripts/licenses.sh $(PLATFORMS) > "$$out" || exit 1; \
	cmp -s "$$out" THIRD_PARTY_LICENSES || { echo "THIRD_PARTY_LICENSES is not up to date: run make licenses"; exit 1; }

check: fmt-check vet licenses-check race ## what CI runs: format, vet, licences, tests with the race detector

vuln: ## look for known vulnerabilities in the code that is reached
	$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./...

clean: ## remove what build and dist made
	rm -f $(BINARY)
	rm -rf $(DIST)

help: ## list the targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  %-15s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

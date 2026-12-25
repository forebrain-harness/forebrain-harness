# Forebrain Harness build/release chain.
#
#   make ui       build the Vue frontend into the Go embed package
#   make build    build the forebrain binary (UI embedded), then install its dictionary and models.json beside it
#   make test     run the Go test suite
#   make hooks    install the repository git hooks (commit title + DCO sign-off)
#   make docker   build the container image
#   make release  build per-platform npm packages (the script rebuilds the UI
#                 first; it is embedded in each binary)
#   make clean    remove build artifacts
#
# The frontend is embedded via go:embed (pkg/gateway). `make build` always
# rebuilds the UI first so the binary serves the current frontend.
#
# The word-segmentation dictionary memory search reads is not embedded: it is
# installed into dict/ beside the binary, which is where forebrain looks for it.
# The model catalog (models.json) is likewise installed beside the binary.
# The tokenizers static library the binary links is fetched into
# third_party/libtokenizers/ by scripts/fetch-libtokenizers.sh (see
# pkg/llm/hftok); the `libtokenizers` target runs it.
#
# The PDFium native library pkg/pdf links is fetched into
# third_party/pdfium/<goos>_<goarch>/ by scripts/fetch-pdfium.sh, which also
# generates a pdfium.pc beside it; the `pdfium` target runs it. go-pdfium's C
# files link through `// #cgo pkg-config: pdfium`, so the only wiring is
# PKG_CONFIG_PATH pointing at that directory (exported below) — pkg-config
# itself must be installed. CGO_CFLAGS/CGO_LDFLAGS are exported as well for
# environments where a pkg-config shim is unreliable.
#
# The CJK fallback fonts PDFium needs for an unembedded standard CJK font are
# fetched into assets/fonts/ by scripts/fetch-pdfium-fonts.sh (the `pdfium-fonts`
# target). install-assets.sh ships them beside the binary as the "fonts" asset
# and the runtime seeds them into $FOREBRAIN_HOME/fonts at startup.
#
# The console font the TUI's icons need in a classic Windows console window is
# fetched into assets/console-fonts/ by scripts/fetch-console-fonts.sh (the
# `console-fonts` target, a build prerequisite on Windows alone). It rides
# beside the binary as the "console-fonts" asset, and only a Windows binary
# ships it: the TUI (pkg/tui) installs it for the user and switches the
# console window to it while it runs.

VERSION      := $(shell cat VERSION)
LDFLAGS      := -s -w -X github.com/forebrain-harness/forebrain-harness/pkg/home.Version=v$(VERSION)
# fts5 compiles SQLite's full-text index into the driver. Memory search
# declares an FTS5 table at schema time, so a binary built without this tag
# fails to open the state database at all.
GOFLAGS      := -trimpath -tags fts5
BIN          := build/bin/forebrain
WEBUI_DIST   := pkg/gateway/dist
# PDFium is per-target; use the host triple. pkg-config finds pdfium.pc here.
PDFIUM_TRIPLE := $(shell go env GOOS)_$(shell go env GOARCH)
PDFIUM_DIR    := $(CURDIR)/third_party/pdfium/$(PDFIUM_TRIPLE)
# Prepend the fetched pdfium.pc dir. When PKG_CONFIG_PATH is unset, a plain
# `$(PDFIUM_DIR):$(PKG_CONFIG_PATH)` would export a trailing empty entry
# (`dir:`), which pkg-config reads as the current directory — so keep the
# concatenation conditional.
ifdef PKG_CONFIG_PATH
export PKG_CONFIG_PATH := $(PDFIUM_DIR):$(PKG_CONFIG_PATH)
else
export PKG_CONFIG_PATH := $(PDFIUM_DIR)
endif
export CGO_CFLAGS := -I$(PDFIUM_DIR)/include $(CGO_CFLAGS)
# fetch-pdfium.sh writes -Wl,-rpath,${libdir} into pdfium.pc so a binary that
# links libpdfium finds the dylib/shared library at run time. The exported
# flags are what any cgo link takes — including one no pkg-config directive
# runs for (cmd/installdict through pkg/memory) — so they must carry the same
# rpath; on Windows the DLL rides PATH beside the binary instead.
ifeq ($(OS),Windows_NT)
PDFIUM_RPATH :=
else
PDFIUM_RPATH := -Wl,-rpath,$(PDFIUM_DIR)/lib
endif
export CGO_LDFLAGS := -L$(PDFIUM_DIR)/lib -lpdfium $(PDFIUM_RPATH) $(CGO_LDFLAGS)

.PHONY: all ui chrome libtokenizers pdfium pdfium-fonts console-fonts build test test-web test-all hooks docker release clean

all: build

## ui: build the frontend straight into the embed package (vite outDir).
## The install runs on every build, as it does in CI and the Dockerfile: it is a
## no-op once node_modules matches the lockfile, and the alternative leaves a
## checkout whose node_modules predates a dependency commit failing the build
## with an unresolved import instead of installing the new package.
ui:
	scripts/gen-subscription-plugins.sh
	find $(WEBUI_DIST) -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
	cd frontend && CI=true corepack pnpm install --frozen-lockfile
	cd frontend && corepack pnpm build

## chrome: build the Chrome extension (editors/chrome/dist). It is platform
## independent, so one build serves every release target, and `forebrain
## browser install` copies it into the forebrain home from beside the binary.
chrome:
	cd editors/chrome && npm ci --no-audit --no-fund
	cd editors/chrome && node build.mjs

## libtokenizers: fetch the tokenizers static library the binary links
## (scripts/fetch-libtokenizers.sh; a no-op when it is already at the go.mod
## version, so this is cheap on every build and test).
libtokenizers:
	scripts/fetch-libtokenizers.sh

## pdfium: fetch the PDFium native library pkg/pdf links
## (scripts/fetch-pdfium.sh; a no-op when the host triple is already at the
## pinned release, so this is cheap on every build and test).
pdfium:
	scripts/fetch-pdfium.sh

## pdfium-fonts: fetch the Noto Sans SC/TC fallback fonts PDFium renders an
## unembedded standard CJK font (STSong-Light, SimSun, ...) with
## (scripts/fetch-pdfium-fonts.sh; a no-op when the pinned files are present).
## They ride beside the binary as the "fonts" asset (llm.assetEntries) and
## pkg/process seeds them into the home at startup.
pdfium-fonts:
	scripts/fetch-pdfium-fonts.sh

## console-fonts: fetch the font the TUI's icons need in a classic Windows
## console window (scripts/fetch-console-fonts.sh; a no-op when the pinned file
## is present). It rides beside the binary as the "console-fonts" asset
## (llm.assetEntries), and only a Windows binary ships it, so a build for any
## other system does not fetch it.
console-fonts:
	scripts/fetch-console-fonts.sh

## build: compile the binary with the embedded UI, then install the dictionary
## and models.json beside it (build/bin/dict, build/bin/models.json)
## CGO is mandatory on every platform (Windows included): it pulls in the
## weixin silk voice decoder, sqlite, and other cgo-backed features.
BUILD_PREREQS := ui libtokenizers pdfium pdfium-fonts
ifeq ($(OS),Windows_NT)
BUILD_PREREQS += console-fonts
endif
build: $(BUILD_PREREQS)
	scripts/gen-subscription-plugins.sh
	CGO_ENABLED=1 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/forebrain
	scripts/install-dictionary.sh $(dir $(BIN))
	scripts/install-assets.sh $(dir $(BIN))
	@echo "built $(BIN) ($(VERSION)) with embedded UI, its dictionary and models.json"

## test: run the Go test suite (CGO on so silk_cgo.go is exercised; fts5 so
## the memory-search FTS5 tables exist). On Windows go test runs every package
## binary from a temporary directory, where the loader cannot see
## third_party/pdfium/windows_amd64/bin: that directory rides PATH for the run,
## the same way the packaged binary carries the DLL beside itself. The timeout
## is raised from the 10m default: the whole repository's packages run at once,
## and on Windows the largest of them (pkg/process) runs past that bound under
## the load without a single test failing.
ifeq ($(OS),Windows_NT)
TEST_PDFIUM_PATH := $(shell cygpath -u "$(CURDIR)" 2>/dev/null || echo "$(CURDIR)")/third_party/pdfium/windows_amd64/bin
TEST_ENV := PATH="$(TEST_PDFIUM_PATH):$$PATH"
else
TEST_ENV :=
endif

test: libtokenizers pdfium pdfium-fonts
	$(TEST_ENV) CGO_ENABLED=1 go test -tags fts5 -timeout 30m ./... -count=1

## test-web: install the frontend workspace and run its typecheck, unit
## tests and build (the same four commands the CI frontend job runs).
test-web:
	cd frontend && pnpm install && pnpm typecheck && pnpm test && pnpm build

## test-all: the whole repository's tests, the Go suite and the frontend's.
test-all: test test-web

## hooks: point git at this repository's hooks (commit title check + DCO
## sign-off). A developer choice: installing them equals agreeing to the DCO.
hooks:
	git config core.hooksPath .githooks

## docker: build the container image (frontend built inside the image)
docker:
	docker build --build-arg FOREBRAIN_VERSION=v$(VERSION) -t forebrain:$(VERSION) .

## release: build per-platform npm packages. The script rebuilds the web UI
## first (make ui) so every binary embeds the current frontend, then packages
## the VS Code extension and installs it into the local editor.
release:
	FOREBRAIN_VERSION=$(VERSION) npm/scripts/build-platform-packages.sh

## clean: drop build outputs. pkg/gateway/dist is gitignored, not a build
## artifact `make build` regenerates, so clean leaves it alone.
clean:
	rm -rf build/bin

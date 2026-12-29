# Makefile for GoplexCLI

# Read the version from the VERSION file. On Windows, Make is 4.x so $(file)
# works and is shell-independent — it resolves from PowerShell/cmd AND Git-Bash.
# macOS ships Make 3.81 (no $(file)), so it falls back to a shell `cat`.
ifeq ($(OS),Windows_NT)
VERSION ?= $(or $(strip $(file <VERSION)),0.1.0)
else
VERSION ?= $(shell cat VERSION 2>/dev/null || echo 0.1.0)
endif
# Build number: the git commit count, so every new commit builds with a
# higher number while VERSION only moves when bumped by hand. Shown next to
# the version ("0.4.0 (build 412)"); the bare VERSION is what the updater
# compares and the library and download servers report.
BUILD ?= $(or $(strip $(shell git rev-list --count HEAD)),0)
LDFLAGS = -ldflags "-s -w -X main.version=$(VERSION) -X main.build=$(BUILD)"

# Newer Linux distros ship only webkit2gtk-4.1, which Wails v2 selects with a
# build tag; older ones still have 4.0, which is the default. Pick whichever
# pkg-config can see so gui-build/gui-dev work on both without hand flags.
WEBKIT_TAG :=
ifneq ($(OS),Windows_NT)
ifeq ($(shell pkg-config --exists webkit2gtk-4.0 2>/dev/null || echo no),no)
ifeq ($(shell pkg-config --exists webkit2gtk-4.1 2>/dev/null && echo yes),yes)
WEBKIT_TAG := webkit2_41
endif
endif
endif
comma := ,
GUI_TAGS = $(if $(WEBKIT_TAG),-tags $(WEBKIT_TAG))
GUI_DEV_TAGS = -tags dev$(if $(WEBKIT_TAG),$(comma)$(WEBKIT_TAG))

# GitHub repository used by the release flow.
REPO = joshkerr/goplexcli

# Termux (Android) support. The packaged Go is -trimpath'd so GOROOT must be
# set explicitly; Android has no upstream toolchain tarball so auto-download
# must be disabled; and some Termux Go builds have an os.Args off-by-one bug
# where argv[0] is dropped, causing every subcommand to mis-dispatch. Probe
# for the bug and prepend a throwaway arg if needed.
ifeq ($(OS),Windows_NT)
# Windows is never Termux; skip the uname probe, which errors under cmd.exe
# ("The system cannot find the path specified.") on every invocation.
GO ?= go
else
ifeq ($(shell uname -o 2>/dev/null),Android)
export GOROOT ?= $(shell readlink -f $$(command -v go) 2>/dev/null | sed 's|/bin/go$$||')
export GOTOOLCHAIN ?= local
export CGO_ENABLED ?= 0
ifeq ($(shell go version 2>/dev/null | grep -c '^go version'),0)
GO := go _shim_
else
GO := go
endif
else
GO ?= go
endif
endif

.PHONY: build install clean test run help lint vet build-all deps bump release-preflight release gui-dev gui-build gui-install gui-deps

# Running `make` with no target shows the help menu instead of building.
.DEFAULT_GOAL := help

# Build the application
build:
	@echo "Building goplexcli v$(VERSION) (build $(BUILD))..."
ifeq ($(OS),Windows_NT)
	@$(GO) build $(LDFLAGS) -o goplexcli.exe ./cmd/goplexcli
	@echo "Build complete: ./goplexcli.exe"
else
	@$(GO) build $(LDFLAGS) -o goplexcli ./cmd/goplexcli
	@echo "Build complete: ./goplexcli"
endif

# Build for all platforms
build-all:
	@echo "Building for all platforms..."
	@mkdir -p build
	@GOOS=darwin GOARCH=amd64 $(GO) build $(LDFLAGS) -o build/goplexcli-darwin-amd64 ./cmd/goplexcli
	@GOOS=darwin GOARCH=arm64 $(GO) build $(LDFLAGS) -o build/goplexcli-darwin-arm64 ./cmd/goplexcli
	@GOOS=linux GOARCH=amd64 $(GO) build $(LDFLAGS) -o build/goplexcli-linux-amd64 ./cmd/goplexcli
	@GOOS=linux GOARCH=arm64 $(GO) build $(LDFLAGS) -o build/goplexcli-linux-arm64 ./cmd/goplexcli
	@GOOS=windows GOARCH=amd64 $(GO) build $(LDFLAGS) -o build/goplexcli-windows-amd64.exe ./cmd/goplexcli
	@GOOS=android GOARCH=arm64 $(GO) build $(LDFLAGS) -o build/goplexcli-android-arm64 ./cmd/goplexcli
	@echo "Build complete: ./build/"

# Install to GOPATH/bin (cross-platform)
install:
	@echo "Installing goplexcli v$(VERSION) (build $(BUILD)) to GOPATH/bin..."
	@$(GO) install $(LDFLAGS) ./cmd/goplexcli/
	@echo "Installation complete"

# Clean build artifacts
clean:
	@echo "Cleaning build artifacts..."
ifeq ($(OS),Windows_NT)
	@cmd /c "if exist goplexcli.exe del /q goplexcli.exe"
	@cmd /c "if exist build rmdir /s /q build"
else
	@rm -f goplexcli
	@rm -rf build/
endif
	@echo "Clean complete"

# Run tests
test:
	@echo "Running tests..."
	@$(GO) test -v ./...

# Run linter
lint:
	@echo "Running linter..."
	@golangci-lint run ./...

# Run go vet
vet:
	@echo "Running go vet..."
	@$(GO) vet ./...

# Run the application
run: build
ifeq ($(OS),Windows_NT)
	@cmd /c goplexcli.exe
else
	@./goplexcli
endif

# Download dependencies
deps:
	@echo "Downloading dependencies..."
	@$(GO) mod download
	@$(GO) mod tidy
	@echo "Dependencies updated"

# --- Desktop GUI -----------------------------------------------------------
# The cross-platform desktop GUI lives in ./gui and is built with Wails v2.
# It reuses the same internal packages as the CLI. Requires the Wails CLI and
# Node.js (see 'make gui-deps'). Builds land in gui/build/bin.

# Install the Wails CLI (one-time). Node.js must already be installed.
gui-deps:
	@echo "Installing Wails CLI..."
	@$(GO) install github.com/wailsapp/wails/v2/cmd/wails@latest
	@echo "Done. Ensure $$(go env GOPATH)/bin is on your PATH."

# Run the GUI in development mode with hot reload.
gui-dev:
	@cd gui/frontend && npm run build
	@cd gui && $(GO) run $(GUI_DEV_TAGS) .

# Build the native GUI binary for the current platform.
gui-build:
	@echo "Building GoplexCLI desktop app v$(VERSION) (build $(BUILD))..."
	@cd gui && wails build -clean -m -nosyncgomod $(GUI_TAGS) -ldflags "-X main.version=$(VERSION) -X main.build=$(BUILD)"
	@echo "Build complete: ./gui/build/bin/"

# Install the icon-enabled desktop GUI. On Windows this installs per-user under
# LOCALAPPDATA and creates a Start Menu shortcut. Pass DESKTOP=1 to also create
# a desktop shortcut. macOS copies the .app into /Applications; Linux installs
# the binary, icon and launcher entry under ~/.local (scripts/install-gui-linux.sh).
gui-install: gui-build
ifeq ($(OS),Windows_NT)
	@powershell -NoProfile -ExecutionPolicy Bypass -File scripts/install-gui-windows.ps1 -Source "gui/build/bin/goplexcli-gui.exe" $(if $(filter 1,$(DESKTOP)),-DesktopShortcut,)
else
	@if [ "$$(uname)" = "Darwin" ]; then \
		rm -rf /Applications/goplexcli-gui.app; \
		ditto gui/build/bin/goplexcli-gui.app /Applications/goplexcli-gui.app; \
		mv /Applications/goplexcli-gui.app/Contents/Resources/iconfile.icns /Applications/goplexcli-gui.app/Contents/Resources/icon-$(BUILD).icns; \
		plutil -replace CFBundleIconFile -string "icon-$(BUILD)" /Applications/goplexcli-gui.app/Contents/Info.plist; \
		plutil -replace CFBundleName -string "Prism" /Applications/goplexcli-gui.app/Contents/Info.plist; \
		plutil -replace CFBundleDisplayName -string "Prism" /Applications/goplexcli-gui.app/Contents/Info.plist; \
		plutil -replace CFBundleShortVersionString -string "$(VERSION)" /Applications/goplexcli-gui.app/Contents/Info.plist; \
		plutil -replace CFBundleVersion -string "$(VERSION).$(BUILD)" /Applications/goplexcli-gui.app/Contents/Info.plist; \
		codesign --force --deep --sign - /Applications/goplexcli-gui.app; \
		touch /Applications/goplexcli-gui.app; \
		/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f -R -trusted /Applications/goplexcli-gui.app; \
		killall Dock Finder 2>/dev/null || true; \
		echo "Installed to /Applications/goplexcli-gui.app"; \
	else \
		sh scripts/install-gui-linux.sh gui/build/bin/goplexcli-gui gui/build/appicon.png; \
	fi
endif

# --- Release ---------------------------------------------------------------
# Release flow (mirrors .github/workflows/release.yml, which triggers on a
# pushed v* tag and uploads the per-platform binaries used by 'goplexcli
# update'):
#
#   make bump V=0.3.0     # write VERSION, commit, push the current branch
#   make release          # run checks, tag v$(VERSION), push the tag
#
# Recipes below use only plain commands (no &&, ||, if/then, or redirects) so
# they run whether Make's shell is cmd.exe (PowerShell) or sh (Git-Bash/macOS).
#
# echo arguments MUST be quoted. GNU Make on Windows fast-paths a recipe line
# with no shell metacharacters straight to CreateProcess, and `echo` is a
# cmd.exe builtin (there is no echo.exe), so a bare `@echo foo` fails with
# "CreateProcess(NULL, echo foo) failed". The quotes are a metacharacter that
# forces Make through the shell, where echo resolves. Likewise a .bat is not a
# CreateProcess-executable, so it is invoked via `cmd /c`.

# Bump the VERSION file, commit, and push. Usage: make bump V=X.Y.Z
bump:
	$(if $(V),,$(error Usage: make bump V=X.Y.Z))
	@echo $(V)>VERSION
	@git add VERSION
	@git commit -m "chore: bump version to $(V)"
	@git push origin HEAD
	@echo "Bumped to $(V) and pushed. Run make release to tag and publish."

# Verify the working tree is clean. git diff exits non-zero on changes, which
# stops make; untracked gitignored build artifacts are not considered.
release-preflight:
	@echo "Checking working tree is clean..."
	git diff --quiet
	git diff --cached --quiet

# Cut a release: auto-increment the patch in VERSION (or pass V=X.Y.Z), commit,
# tag, and push. The tag triggers the GitHub build/publish of all platforms.
# Gated on vet + tests so a broken build is never tagged.
# Usage: make release            (auto-increment patch)
#        make release V=X.Y.Z     (explicit version)
release: release-preflight vet test
ifeq ($(OS),Windows_NT)
	@cmd /c scripts\release.bat $(V)
else
	@sh scripts/release.sh $(V)
endif

# Show help
help:
	@echo "GoplexCLI Makefile  (current version: v$(VERSION))"
	@echo ""
	@echo "Usage:"
	@echo "  make build       - Build the application"
	@echo "  make build-all   - Build for all platforms"
	@echo "  make install     - Install to GOPATH/bin"
	@echo "  make clean       - Remove build artifacts"
	@echo "  make test        - Run tests"
	@echo "  make lint        - Run golangci-lint"
	@echo "  make vet         - Run go vet"
	@echo "  make run         - Build and run"
	@echo "  make gui-deps    - Install the Wails CLI (for the desktop GUI)"
	@echo "  make gui-dev     - Run the desktop GUI with hot reload"
	@echo "  make gui-build   - Build the native desktop GUI binary"
	@echo "  make gui-install - Build and install the GUI (DESKTOP=1 adds a desktop shortcut)"
	@echo "  make deps        - Download and tidy dependencies"
	@echo "  make bump V=X.Y.Z - Bump VERSION, commit, and push"
	@echo "  make release     - Tag v\$$(VERSION) and push to publish a release"
	@echo "  make help        - Show this help message"

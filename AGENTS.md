# AGENTS.md - Development Guide for AI Agents

This document provides comprehensive guidance for AI agents working in the GoplexCLI codebase. It documents commands, patterns, conventions, and gotchas specific to this project.

---

## Table of Contents

1. [Project Overview](#project-overview)
2. [Essential Commands](#essential-commands)
3. [Project Structure](#project-structure)
4. [Code Patterns & Conventions](#code-patterns--conventions)
5. [Dependencies & External Tools](#dependencies--external-tools)
6. [Testing Strategy](#testing-strategy)
7. [Important Gotchas](#important-gotchas)
8. [Platform-Specific Considerations](#platform-specific-considerations)
9. [Configuration & Security](#configuration--security)
10. [CI/CD Pipeline](#cicd-pipeline)

---

## Project Overview

**GoplexCLI** is a Go-based CLI, daemon suite, and Wails v2 + React/TypeScript desktop GUI for browsing, streaming, syncing, and downloading media from Plex servers and locally indexed folders. It integrates with external tools (`fzf`, `mpv`, `rclone`, `chafa`) for the terminal UI, and serves companion apps (including `goplexcli-ios`) via LAN/Tailscale sync (`:47820`), remote download daemons (`:47821`), and a local library server (`:47822`).

**Key Technologies:**
- Go 1.24.0
- Wails v2 + React 18 / TypeScript / Vite (`gui/` & `gui/frontend/`)
- Cobra (CLI framework), Bubble Tea + Lipgloss (TUI)
- PlexGo SDK (Plex API) + custom rclone-golib (downloads/transfers)
- Pure-Go SQLite + FTS5 (`modernc.org/sqlite`) optional library index (`internal/cache/sqlite_index.go`)
- Happy-Eyeballs LAN↔Tailscale failover for remote daemons, Plex playback, hero metadata, and poster cache

**Platform Support:** macOS, Linux, Windows (AMD64 and ARM64)

---

## Essential Commands

### Building

```bash
# Build the binary
make build

# Build for all platforms (creates ./build/ directory)
make build-all

# Manual build
go build -o goplexcli ./cmd/goplexcli
```

**Output:**
- macOS/Linux: `goplexcli`
- Windows: `goplexcli.exe`

The fzf preview pane is rendered by the hidden `__preview` subcommand of the
same binary, so there is no separate helper to install or distribute.

### Testing

```bash
# Run all Go tests
go vet ./...
go test ./...

# With race detection (not on Windows)
go test -race ./...

# Frontend typecheck, unit tests, and production bundle
cd gui/frontend
npx tsc --noEmit && npm test && npm run build
```

Both Go (`go vet ./...`, `go test -race ./...`) and the desktop GUI frontend (`npx tsc --noEmit`, `npm test`, `npm run build`) are gated in `.github/workflows/ci.yml`.

### Installation

```bash
# Install to /usr/local/bin (requires sudo on Unix)
make install

# Manual installation
sudo cp goplexcli /usr/local/bin/
```

### Cleanup

```bash
# Remove build artifacts
make clean
```

### Dependency Management

```bash
# Download and tidy dependencies
make deps

# Or manually
go mod download
go mod tidy
```

### Running the Application

```bash
# Build and run
make run

# Or directly
./goplexcli

# Common workflows
./goplexcli login                # Authenticate with Plex
./goplexcli cache reindex        # Build media cache
./goplexcli browse               # Browse and play media
./goplexcli cache info           # View cache statistics
./goplexcli config               # Show current configuration
```

---

## Project Structure

```
goplexcli/
├── cmd/
│   └── goplexcli/           # Main CLI + `serve` daemon application
├── gui/                     # Wails v2 desktop GUI backend
│   ├── app.go               # Wails App struct, lifecycle, config reload
│   ├── browse.go            # Filtering & indexed show grouping
│   ├── hero.go              # Hero Showcase slides & Plex/TMDB enrichment
│   ├── lansync.go           # GUI LAN sync + /favorites + /progress hooks
│   ├── libraries.go         # Local media folders + debounced cache save
│   ├── media.go             # Cache memoization, mediaIndex, DTOs, artwork URLs
│   ├── media_sort.go        # Movie/show sorting & bounded-heap recent queries
│   ├── media_search.go      # Fuzzy title search, field queries, people search
│   ├── playback.go          # mpv playback, failover, in-memory progress updates
│   ├── poster_cache.go      # Loopback poster proxy, fallback URLs, cooldown prune
│   ├── remote.go            # Remote download daemon client (Happy Eyeballs)
│   └── frontend/            # React + TypeScript + Vite SPA (with A–Z PosterGrid)
├── internal/
│   ├── artwork/             # Cover-art embedding (Apple TV / TMDB / Netflix)
│   ├── cache/               # media.json cache + optional SQLite/FTS5 sidecar index
│   ├── config/              # Platform paths, PlexServer/RemoteServer/Library fallbacks
│   ├── dlengine/            # rclone download engine & job tracking
│   ├── dlserver/            # `goplexcli serve` HTTP daemon (:47821)
│   ├── favorites/           # LWW-merged favorites store
│   ├── lansync/             # :47820 sync server (ETag/304, .gz cache, /cache/delta, /favorites, /progress)
│   ├── library/             # Local media folder indexer + Continue Watching
│   ├── libserver/           # Local library streaming/poster/timeline server (:47822)
│   ├── player/              # mpv wrapper & multi-monitor placement
│   ├── plex/                # Plex API client
│   ├── preview/             # fzf preview-pane renderer (`__preview` subcommand)
│   ├── progress/            # mpv IPC progress tracker
│   ├── subtitles/           # Wyzie / OpenSubtitles lookup
│   ├── tmdb/                # TMDB metadata & artwork client
│   └── ui/                  # fzf + Bubble Tea browser
├── .github/workflows/
│   ├── ci.yml               # Go (test/vet/lint/build) + Frontend (tsc/test/build) CI
│   └── release.yml          # Automated binary releases
├── Makefile
├── go.mod / go.sum
└── README.md
```

### Single-Binary Architecture

GoplexCLI ships as a **single binary**. fzf's `--preview` flag executes a
command for each line; goplexcli satisfies it by re-invoking itself with the
hidden `__preview <data-file> <index>` subcommand (see `internal/preview`).
The data file is a temporary JSON document containing the media list plus the
Plex token, written with mode 0600 to keep the token off-disk for other users.

---

## Code Patterns & Conventions

### Error Handling

**Consistent wrapping with context:**
```go
if err != nil {
    return fmt.Errorf("failed to fetch media: %w", err)
}
```

**Graceful degradation:**
```go
// Missing tools → user-friendly errors
exec.LookPath("fzf")  // Check if tool exists before using

// Missing config → return empty struct instead of failing
if os.IsNotExist(err) {
    return &Cache{Media: []plex.MediaItem{}, LastUpdated: time.Time{}}, nil
}

// Exit code 130 (Ctrl-C in fzf) → treated as user cancellation
if exitErr.ExitCode() == 130 {
    fmt.Println(warningStyle.Render("Cancelled"))
    return nil
}
```

### Context Usage

**Pass context for cancellable operations:**
```go
func GetAllMedia(ctx context.Context, progressCallback ProgressCallback) ([]MediaItem, error)
func Download(ctx context.Context, remotePath string, localPath string) error
```

**No context for simple file I/O:**
```go
func Load() (*Cache, error)
func Save() error
```

### Nil Safety Helpers

Plex API responses use pointers (`*string`, `*int`). Helper functions handle nil values:

```go
func valueOrEmpty(s *string) string {
    if s == nil { return "" }
    return *s
}

func valueOrZeroInt(v *int) int {
    if v == nil { return 0 }
    return *v
}
```

### Validation Pattern

Explicit `Validate()` methods on types:

```go
func (c *Config) Validate() error {
    if strings.TrimSpace(c.PlexURL) == "" {
        return fmt.Errorf("plex_url is required")
    }
    // ...
}
```

### Styling with Lipgloss

Package-level style variables in `cmd/goplexcli/main.go`:

```go
var (
    titleStyle = lipgloss.NewStyle().
        Bold(true).
        Foreground(lipgloss.Color("205")). // Pink
        MarginBottom(1)

    successStyle = lipgloss.NewStyle().
        Foreground(lipgloss.Color("42"))   // Green

    errorStyle = lipgloss.NewStyle().
        Foreground(lipgloss.Color("196")).  // Red
        Bold(true)

    infoStyle = lipgloss.NewStyle().
        Foreground(lipgloss.Color("86"))   // Cyan

    warningStyle = lipgloss.NewStyle().
        Foreground(lipgloss.Color("214"))  // Orange
)
```

**Usage:**
```go
fmt.Println(successStyle.Render("✓ Success"))
fmt.Println(errorStyle.Render("Error: something failed"))
```

### Progress Callbacks

Functional pattern for long-running operations:

```go
type ProgressCallback func(libraryName string, itemCount int, totalLibraries int, currentLibrary int)

func (c *Client) GetAllMedia(ctx context.Context, progressCallback ProgressCallback) ([]MediaItem, error) {
    // Call callback with progress updates
    if progressCallback != nil {
        progressCallback(lib.Title, len(media), totalLibs, currentLib)
    }
}
```

### Media Formatting

Consistent across all interfaces:

```go
// Movies: "Title (Year)"
func (m *MediaItem) FormatMediaTitle() string {
    if m.Type == "movie" {
        return fmt.Sprintf("%s (%d)", m.Title, m.Year)
    }
    // Episodes: "ShowName - S01E05 - EpisodeTitle"
    if m.Type == "episode" {
        return fmt.Sprintf("%s - S%02dE%02d - %s", 
            m.ParentTitle, m.ParentIndex, m.Index, m.Title)
    }
}
```

### File Path Handling

**Always use `filepath.Join()` for cross-platform compatibility:**
```go
import "path/filepath"

cachePath := filepath.Join(cacheDir, "media.json")
```

**Temp files:**
```go
tempFile := filepath.Join(os.TempDir(), "goplexcli-preview-data.json")
defer os.Remove(tempFile)  // Cleanup
```

### Async Operations in Bubble Tea

```go
// Command pattern for async work
func downloadPosterCmd(url string) tea.Cmd {
    return func() tea.Msg {
        // Do work
        return posterDownloadedMsg{url: url, data: data}
    }
}

// Handle in Update()
case posterDownloadedMsg:
    m.posterData[msg.url] = msg.data
    return m, renderPosterCmd(msg.data)
```

---

## Dependencies & External Tools

### Go Dependencies

**Production:**
- `github.com/LukeHagar/plexgo` v0.28.1 - Plex API SDK (partially used - see gotchas)
- `github.com/charmbracelet/bubbletea` - TUI framework
- `github.com/charmbracelet/bubbles` - TUI components
- `github.com/charmbracelet/lipgloss` - Terminal styling
- `github.com/spf13/cobra` - CLI framework
- `github.com/joshkerr/rclone-golib` - Custom rclone wrapper with progress bars
- `github.com/sahilm/fuzzy` - Fuzzy search
- `golang.org/x/term` - Secure password input

### External Tools (Required by Users)

Must be in PATH or configured in `config.json`:

- **fzf** - Fuzzy finder for media browsing
- **mpv** - Media player for streaming
- **rclone** - File transfer tool for downloads
- **chafa** (optional) - Terminal image viewer for posters

**Detection pattern:**
```go
fzfPath, err := exec.LookPath("fzf")
if err != nil {
    return fmt.Errorf("fzf not found in PATH. Install with: brew install fzf")
}
```

---

## Testing Strategy

### Current State

**No tests currently exist in the codebase.**

### Testing Recommendations for Future Work

When adding tests:

1. **Unit tests** for:
   - `internal/cache` - Cache load/save, formatting
   - `internal/config` - Path resolution, validation
   - Media formatting helpers in `internal/plex`

2. **Integration tests** for:
   - Plex API calls (require test server or mocking)
   - fzf/mpv/rclone integrations (require tools installed)

3. **Test patterns to use:**
   ```go
   func TestCacheLoadEmpty(t *testing.T) {
       // Setup temp dir
       tempDir := t.TempDir()
       
       // Test logic
       
       // Assertions
       if got != want {
           t.Errorf("got %v, want %v", got, want)
       }
   }
   ```

4. **Avoid testing external tools directly** - use interfaces and mocks

---

## Important Gotchas

### 1. Hardcoded Rclone Path Conversion

**Location:** `internal/plex/client.go` (in `convertToRclonePath` function)

```go
// HARDCODED: Strips /home/joshkerr/ prefix specifically
// HARDCODED: plexcloudservers and plexcloudservers2 remote names
func convertToRclonePath(filePath string) string {
    // Removes /home/joshkerr/ prefix
    // Adds : after remote name (e.g., plexcloudservers2:/Media/...)
}
```

**Why?** This is specific to the original developer's Plex setup.

**For contributions:** This should be made configurable via `config.json`:
```json
{
  "plex_path_prefix": "/home/joshkerr",
  "rclone_remote_mapping": {
    "plexcloudservers": "plexcloudservers:",
    "plexcloudservers2": "plexcloudservers2:"
  }
}
```

### 2. PlexGo SDK Limitations

**Location:** `internal/plex/client.go:84-125`

The Plex SDK has unmarshaling issues with library sections. **Solution:** Use direct HTTP requests instead:

```go
// Don't use: c.sdk.Library.GetLibraries()
// Use custom HTTP:
func (c *Client) GetLibraries(ctx context.Context) ([]Library, error) {
    url := fmt.Sprintf("%s/library/sections?X-Plex-Token=%s", c.serverURL, c.token)
    // Manual HTTP request + JSON parsing
}
```

**Pattern:** When SDK fails, fall back to direct HTTP with custom structs.

### 3. Preview Subcommand Communication

**Location:** `internal/preview/preview.go` and `internal/ui/fzf.go`

The fzf preview pane is rendered by re-invoking the same goplexcli binary
through its hidden `__preview` subcommand. Data is passed via a **temporary
JSON file**:

```go
// Main process writes:
tempFile := filepath.Join(os.TempDir(), "goplexcli-preview-data.json")
os.WriteFile(tempFile, jsonData, 0600)  // 0600 for token security

// Preview subcommand reads:
data, err := os.ReadFile(tempFile)
```

**Security:** File permissions are `0600` because the JSON contains the Plex auth token.

**Platform-specific wrapper scripts** (just thin shims that call back into
goplexcli):
- Unix: Shell script (`.sh`)
- Windows: Batch script (`.bat`)

### 4. Exit Code 130 = User Cancellation

**Location:** `internal/ui/fzf.go`

```go
if exitErr, ok := err.(*exec.ExitError); ok {
    if exitErr.ExitCode() == 130 {
        // User pressed Ctrl-C in fzf
        return "", nil  // Not an error
    }
}
```

Exit code 130 is standard for Ctrl-C interrupts. Don't treat it as an error.

### 5. File Permissions Matter

```go
// Config file (contains token) - MUST be private
os.WriteFile(configPath, data, 0600)

// Cache file (no secrets) - can be readable
os.WriteFile(cachePath, data, 0644)

// Directories
os.MkdirAll(configDir, 0755)
```

### 6. No Global State

**Pattern:** Everything is passed explicitly - no global variables for config or state.

```go
// Good: Pass explicitly
func runBrowse(cmd *cobra.Command, args []string) error {
    cfg, err := config.Load()
    client, err := plex.New(cfg.PlexURL, cfg.PlexToken)
}

// Bad: Don't use global config
var globalConfig *config.Config  // ❌ Avoid
```

### 7. Progress Output Uses `\r` for In-Place Updates

```go
fmt.Printf("\r%s %s (%d items)", 
    infoStyle.Render("Processing"), 
    libName, 
    itemCount)
// \r moves cursor to start of line for overwrite
```

Final line needs `\n` to avoid terminal corruption:
```go
fmt.Printf("\n")  // After progress loop
```

---

## Platform-Specific Considerations

### Config Directories

```go
switch runtime.GOOS {
case "darwin":
    return filepath.Join(home, ".config", "goplexcli")
case "windows":
    appData := os.Getenv("APPDATA")
    return filepath.Join(appData, "goplexcli")
case "linux":
    xdgConfig := os.Getenv("XDG_CONFIG_HOME")
    if xdgConfig != "" {
        return filepath.Join(xdgConfig, "goplexcli")
    }
    return filepath.Join(home, ".config", "goplexcli")
}
```

### Binary Extensions

```go
// Windows detection
if runtime.GOOS == "windows" {
    binaryName = "goplexcli.exe"
}
```

### Path Separators

**Always use `filepath.Join()`** - it handles `/` vs `\` automatically.

```go
// Good
filepath.Join("dir", "subdir", "file.txt")

// Bad
"dir/subdir/file.txt"  // ❌ Breaks on Windows
```

### Makefile Platform Detection

```makefile
ifeq ($(OS),Windows_NT)
	@go build -o goplexcli.exe ./cmd/goplexcli
else
	@go build -o goplexcli ./cmd/goplexcli
endif
```

### Shell Script Escaping

```go
// Unix shell script
script := fmt.Sprintf(`#!/bin/bash
'%s' __preview '%s' "$1"
`, exe, dataPath)

// Windows batch script
script := fmt.Sprintf(`@echo off
"%s" __preview "%s" %%1
`, exe, dataPath)
```

---

## Configuration & Security

### Config File Structure

**Location:** Platform-specific (see above)

```json
{
  "plex_url": "http://192.168.1.100:32400",
  "plex_token": "xxxxxxxxxxxxxxxxxxxx",
  "plex_username": "username",
  "mpv_path": "mpv",
  "rclone_path": "rclone",
  "fzf_path": "fzf"
}
```

### Security Practices

1. **No password storage** - only tokens
2. **Config file permissions:** `0600` (user-only read/write)
3. **Hidden password input:** `term.ReadPassword()`
4. **Token display:** Truncated to 10 chars in UI
5. **No secrets in logs**

```go
// Don't log tokens
log.Printf("Token: %s", token)  // ❌

// Truncate for display
truncatedToken := token
if len(token) > 10 {
    truncatedToken = token[:10] + "..."
}
fmt.Printf("Token: %s\n", truncatedToken)  // ✓
```

### Validation

```go
func (c *Config) Validate() error {
    if strings.TrimSpace(c.PlexURL) == "" {
        return fmt.Errorf("plex_url is required")
    }
    if strings.TrimSpace(c.PlexToken) == "" {
        return fmt.Errorf("plex_token is required")
    }
    return nil
}
```

---

## CI/CD Pipeline

### GitHub Actions Workflows

**`.github/workflows/ci.yml`** - Continuous Integration

- **Triggers:** Push to `main`, pull requests
- **Matrix:**
  - OS: Ubuntu, macOS, Windows
  - Go version: 1.24
- **Steps:**
  1. Checkout code
  2. Set up Go
  3. Cache Go modules
  4. Download dependencies
  5. Verify dependencies
  6. Build (`go build ./cmd/goplexcli`)
  7. Test with coverage (race detector on Unix only)
  8. Upload coverage to Codecov (Ubuntu only)
- **Lint:** golangci-lint (Ubuntu only)

**`.github/workflows/release.yml`** - Release Automation

- **Trigger:** Git tags matching `v*` (e.g., `v1.0.0`)
- **Builds for:**
  - darwin-amd64, darwin-arm64
  - linux-amd64, linux-arm64
  - windows-amd64
- **Creates:**
  - `.tar.gz` archives (macOS, Linux)
  - `.zip` archives (Windows)
  - GitHub Release with auto-generated notes
- **Note:** Builds the single `cmd/goplexcli` binary (preview rendering is built in)

### Release Process

```bash
# Create and push tag
git tag -a v1.0.0 -m "Release v1.0.0"
git push origin v1.0.0

# GitHub Actions automatically:
# 1. Builds binaries for all platforms
# 2. Creates archives
# 3. Publishes GitHub Release
```

---

## Common Workflows for Agents

### Adding a New Command

1. Add command in `cmd/goplexcli/main.go`:
   ```go
   newCmd := &cobra.Command{
       Use:   "mycommand",
       Short: "Description",
       RunE:  runMyCommand,
   }
   rootCmd.AddCommand(newCmd)
   ```

2. Implement handler:
   ```go
   func runMyCommand(cmd *cobra.Command, args []string) error {
       // Load config
       cfg, err := config.Load()
       if err != nil {
           return fmt.Errorf("failed to load config: %w", err)
       }
       
       // Your logic
       
       return nil
   }
   ```

3. Use lipgloss styles for output
4. Handle errors gracefully
5. Test manually: `make build && ./goplexcli mycommand`

### Adding New Configuration Options

1. Update `internal/config/config.go`:
   ```go
   type Config struct {
       // Existing fields...
       NewOption string `json:"new_option"`
   }
   ```

2. Update `Validate()` if needed
3. Update README.md config section
4. Regenerate cache if config affects media: `./goplexcli cache reindex`

### Modifying Plex API Calls

1. Check if SDK method works (test first)
2. If SDK fails, use direct HTTP:
   ```go
   url := fmt.Sprintf("%s/some/endpoint?X-Plex-Token=%s", c.serverURL, c.token)
   req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
   // Add headers, do request, parse JSON
   ```
3. Create custom struct for response
4. Use helper functions for nil pointer fields

### Cross-Platform File Operations

```go
// Get config directory (platform-specific)
configDir, err := config.GetConfigDir()

// Build paths
filePath := filepath.Join(configDir, "myfile.json")

// Create directories
os.MkdirAll(configDir, 0755)

// Write files with correct permissions
os.WriteFile(filePath, data, 0644)
```

---

## Documentation Standards

When modifying code:

1. **Update README.md** for user-facing changes
2. **Update this file (AGENTS.md)** for developer patterns
3. **Add inline comments** for non-obvious logic
4. **Update CONTRIBUTING.md** if process changes
5. **Keep PROJECT_SUMMARY.md** in sync with architecture

**Commit message style:**
```
Add feature for sorting media by rating

- Implement sorting in cache module
- Add --sort flag to browse command
- Update documentation
```

---

## Quick Reference

### File Permissions
- Config files: `0600` (contains secrets)
- Cache files: `0644` (no secrets)
- Directories: `0755`
- Temp files with tokens: `0600`

### GUI Playback

- On macOS, fit mpv to the visible desktop to keep the Dock available.
  Tab recreates the windowed video output on the chosen display. Only use
  the fullscreen toggle path when already fullscreen on macOS.
- A macOS mpv exit 2 before any tracked position gets one retry through
  `gui/playback_relay.go`. Keep the relay on loopback, limited to the
  resolved files for that play, and preserve byte ranges for seeking.
  Each attempt needs its own IPC socket and tracker.
- Subtitle selections in `gui/subtitles.go` are scoped by server and
  media key. Pass the chosen local SRT only to its playlist entry and leave
  local paths untouched in the macOS relay. Keep the API key out of responses,
  file-host requests and the synced library cache.
- Wyzie uses negative file IDs and a bounded in-memory map of signed links.
  Only send IDs and metadata to Wails. Keep `wyzie.key` and `opensubtitles.token`
  private. Wyzie URLs contain credentials and must stay out of logs and errors.

### GUI Poster Pipeline

- `gui/media.go` exposes opaque poster URLs through a loopback-only HTTP server
  started by `gui/poster_cache.go` on an ephemeral port.
- `gui/poster_cache.go` requests resized images from Plex's
  `/photo/:/transcode` endpoint and maintains a bounded persistent disk cache.
- Plex tokens stay in the Go backend and must not be placed in frontend image
  URLs. Do not use Wails asset middleware for posters: Wails v2's external dev
  asset handler is incompatible with custom middleware under Vite 5.
- Grid and detail renditions use different dimensions; avoid returning original
  full-size Plex artwork to poster cards.
- `PosterGrid.tsx` prioritizes the visible viewport and performs bounded idle
  prefetching for upcoming rows.
- Poster fetches that fail are suppressed for 15 minutes in memory
  (`poster_cache.go` failure backoff), so a poster Plex always rejects is not
  re-fetched on every serve/warm. `gui/media.go` keys the in-memory media
  cache by item key and by show once per cache generation, and precomputes
  sort keys instead of lowercasing inside comparators; `recentlyAddedCards`
  uses a bounded heap for its 60-card previews.
- Frontend grid loads reconcile by card key (`lib/reconcile.ts`), preserving
  unchanged card references so memoized `PosterCard`s skip re-rendering on
  quiet refreshes; `retainEqual` does the same for status polls.
- When the poster grid changes columns or row height, preserve the first visible
  item and its offset within the row. Keep browser scroll anchoring disabled on
  its scroll container so it does not fight the virtualized spacer adjustments.
  Wait for the resized rows to be measured before restoring the anchor. Run
  `npm test` in `gui/frontend` for the scroll-reflow regression tests.
- Movie and show details share the `goplex:downloadTarget` localStorage
  preference. Persist explicit picker changes only; the remote-server list is
  initially empty while loading and must not overwrite the remembered target.
- `make gui-dev` deliberately builds `frontend/dist` and launches the app with
  `go run -tags dev ./gui`. The `dev` tag is required by Wails. Do not switch
  it to the external Vite 5 dev server: that
  combination can load React without injecting the Wails bridge.
- Avoid using a globally installed Wails CLI for ordinary development; a newer
  CLI can silently upgrade the repository's Go and Wails versions.

### GUI Detail Drawer

- The drawer's title is fetched by key (`api.getItem`), never taken from the
  grid's cards. `App.tsx` tracks the key it shows and the one last asked for
  (`shownKey`/`wantedKey`) so a slow fetch can't overwrite a newer pick or
  reopen a closed drawer. After any library change `refreshDrawer` reloads the
  title by key (closing only if it's gone); `media:changed` remaps a renamed
  show's key first.
- Refresh the grid in the background with `loadCategory(cat, { quiet: true })`:
  the skeleton collapses the grid and loses its scroll position. Don't make
  the category-load effect depend on the `status` object (every status
  refresh would reload the grid).
- `DRAWER_WIDTH` (`DetailPanel.tsx`) sizes both the drawer and the grid's
  right padding; it narrows so the grid keeps a poster column at the 800 px
  minimum window width.
- Controls inside the drawer take Escape before it: a window capture-phase
  listener with `stopImmediatePropagation` (Select, ConflictModal) or
  `preventDefault` (the fix-match panel); App's handler skips handled events.

### Color Codes (Lipgloss)
- 205: Pink (titles)
- 42: Green (success)
- 196: Red (errors)
- 86: Cyan (info)
- 214: Orange (warnings)

### Build Targets
- Single binary: `./cmd/goplexcli` (the fzf preview renderer ships as the
  hidden `__preview` subcommand inside it)

### Go Version
- Minimum: 1.24.0 (specified in `go.mod`)
- CI tests on: 1.24

### External Tool Detection
```go
path, err := exec.LookPath("toolname")
if err != nil {
    return fmt.Errorf("toolname not found")
}
```

---

## Contact & Resources

- **Repository:** https://github.com/joshkerr/goplexcli
- **Issues:** GitHub Issues
- **Plex API Docs:** https://github.com/LukeHagar/plexgo
- **Charm Libraries:** https://charm.sh/

---

*Last updated: December 2024*

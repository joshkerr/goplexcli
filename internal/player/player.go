// Package player provides media playback functionality using external players.
// It supports playing single files or multiple files as a playlist using mpv.
package player

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

var plexTokenPattern = regexp.MustCompile(`(?i)(X-Plex-Token=)[^&\s]+`)

// PlaybackError reports that mpv exited with one of its documented failure
// codes (1 = fatal error, 2 = file could not be played, 3 = some files failed)
// or was killed by a signal. A clean exit — including the user quitting — is
// not a PlaybackError.
type PlaybackError struct {
	ExitCode int    // mpv's exit code; -1 when killed by a signal
	Signal   string // signal name when killed by a signal, "" otherwise
	Detail   string // most relevant output line, "" if mpv wrote nothing useful
}

func (e *PlaybackError) Error() string {
	cause := fmt.Sprintf("mpv exited %d", e.ExitCode)
	if e.Signal != "" {
		cause = "mpv died: " + e.Signal
	}
	if e.Detail == "" {
		return cause
	}
	return cause + ": " + e.Detail
}

// PlayOutcome describes how an mpv run ended, error or not, so callers can
// spot streams that "played" without ever starting (e.g. an instant EOF that
// exits 0).
type PlayOutcome struct {
	ExitCode  int    // 0 on clean exit; -1 when killed by a signal
	Signal    string // signal name when killed by a signal, "" otherwise
	ErrorLine string // most relevant output line, token-redacted
}

// outputTailLines bounds how much of mpv's output is retained for error
// reporting; mpv's status line churn would otherwise grow without limit.
const outputTailLines = 40

// outputTail is an io.Writer that keeps the last outputTailLines lines written
// to it. mpv redraws its status line with \r, so both \r and \n end a line.
type outputTail struct {
	mu   sync.Mutex
	line []byte
	tail []string
}

func (t *outputTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range p {
		if b == '\n' || b == '\r' {
			t.push()
			continue
		}
		t.line = append(t.line, b)
	}
	return len(p), nil
}

func (t *outputTail) push() {
	if len(t.line) > 0 {
		t.tail = append(t.tail, string(t.line))
		if len(t.tail) > outputTailLines {
			t.tail = t.tail[1:]
		}
	}
	t.line = t.line[:0]
}

// Lines returns the retained output lines, including any unterminated final line.
func (t *outputTail) Lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.push()
	return append([]string(nil), t.tail...)
}

// errorLineFromOutput picks the output line most likely to explain a playback
// failure: the last line mentioning an error, or failing that the last
// non-empty line.
func errorLineFromOutput(lines []string) string {
	var failedOpen string
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.ToLower(lines[i])
		// mpv's final summary would hide the underlying network or file error.
		if strings.HasPrefix(l, "exiting...") {
			continue
		}
		if strings.HasPrefix(l, "failed to open http") {
			if failedOpen == "" {
				failedOpen = lines[i]
			}
			continue
		}
		if strings.Contains(l, "error") || strings.Contains(l, "failed") ||
			strings.Contains(l, "cannot") || strings.Contains(l, "unable") {
			return redactPlexToken(lines[i])
		}
	}
	if failedOpen != "" {
		return redactPlexToken(failedOpen)
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return redactPlexToken(lines[i])
		}
	}
	return ""
}

func redactPlexToken(line string) string {
	return plexTokenPattern.ReplaceAllString(line, "${1}[REDACTED]")
}

// PlaybackOptions configures MPV playback behavior.
type PlaybackOptions struct {
	SocketPath string // IPC socket path for progress tracking (Unix socket or Windows named pipe, empty to disable)
	StartPos   int    // Start position in seconds (0 to start from beginning)
	// Subtitles holds external subtitle files (paths or URLs) per stream,
	// parallel to the stream URLs: Subtitles[i] loads only with stream i.
	// Shorter than the stream list, or nil, means the rest have none.
	Subtitles [][]string
	// Fullscreen opens mpv fullscreen. Windowed GUI playback fits the desktop.
	Fullscreen bool
	// Screen chooses the monitor mpv opens on and enables Tab to
	// move playback to the next monitor; nil leaves screen choice to mpv.
	Screen *ScreenPlan
}

// MPVPlayer implements the Player interface using mpv media player.
// It provides high-quality media playback with seeking support.
type MPVPlayer struct {
	// Path is the path to the mpv executable. If empty, "mpv" is used.
	Path string
}

// NewMPVPlayer creates a new MPVPlayer with the specified path.
// If path is empty, the system PATH will be searched for mpv.
func NewMPVPlayer(path string) *MPVPlayer {
	return &MPVPlayer{Path: path}
}

// Play plays a single media URL.
func (p *MPVPlayer) Play(ctx context.Context, url string) error {
	return p.PlayMultiple(ctx, []string{url})
}

// PlayMultiple plays multiple URLs as a playlist.
// Users can navigate between items using 'n' (next) in mpv.
func (p *MPVPlayer) PlayMultiple(ctx context.Context, urls []string) error {
	if len(urls) == 0 {
		return fmt.Errorf("no stream URLs provided")
	}
	_, err := playWithMPV(p.getPath(), urls, PlaybackOptions{})
	return err
}

// IsAvailable checks if mpv is available on the system.
func (p *MPVPlayer) IsAvailable() bool {
	_, err := exec.LookPath(p.getPath())
	return err == nil
}

// getPath returns the mpv path, defaulting to "mpv" if not set.
func (p *MPVPlayer) getPath() string {
	if p.Path == "" {
		return "mpv"
	}
	return p.Path
}

// buildMPVArgs constructs the argument list for MPV.
func buildMPVArgs(urls []string, socketPath string, startPos int, fullscreen bool, screen *ScreenPlan, subtitles ...[]string) []string {
	args := []string{
		"--force-seekable=yes",
		"--hr-seek=yes",
	}

	if screen != nil {
		// GUI streams are direct files. A failed request mustn't trigger
		// youtube-dl or obscure the original network error.
		args = append(args, "--no-ytdl", "--no-msg-color")
	}
	if fullscreen {
		args = append(args, "--fs")
	} else if screen != nil && runtime.GOOS == "darwin" {
		// macOS fullscreen hides the Dock. Fit the visible desktop instead,
		// leaving manual fullscreen available in mpv.
		args = append(args, "--no-fs", "--autofit=100%x100%", "--macos-geometry-calculation=visible")
	}

	if screen != nil && screen.Screen != ScreenAny {
		// Both, so the window is created on the screen it will fill: a window
		// created on one monitor and fullscreened on another crosses a DPI
		// boundary, which is what mpv gets wrong.
		args = append(args,
			fmt.Sprintf("--screen=%d", screen.Screen),
			fmt.Sprintf("--fs-screen=%d", screen.Screen))
	}

	// Add IPC server if specified (Unix socket on macOS/Linux, named pipe on Windows)
	if socketPath != "" {
		args = append(args, fmt.Sprintf("--input-ipc-server=%s", socketPath))
	} else {
		// Only disable resume playback if we're not tracking
		args = append(args, "--no-resume-playback")
	}

	// Add start position if specified
	if startPos > 0 {
		args = append(args, fmt.Sprintf("--start=%d", startPos))
	}

	for i, u := range urls {
		var subs []string
		if i < len(subtitles) {
			subs = subtitles[i]
		}
		if len(subs) == 0 {
			args = append(args, u)
			continue
		}
		// mpv's options are global across the playlist; --{ … --} scopes
		// these to this one file. -append adds each as a single item, so a
		// URL's ":" isn't taken for a path-list separator.
		args = append(args, "--{")
		if len(subs) == 1 && filepath.IsAbs(subs[0]) {
			// A local picker selection overrides the default for this file only.
			args = append(args, "--sid=auto", "--sub-visibility=yes")
		}
		for _, sub := range subs {
			args = append(args, "--sub-files-append="+sub)
		}
		args = append(args, u, "--}")
	}
	return args
}

// playWithMPV executes mpv and reports how the run ended. The outcome is
// non-nil whenever mpv actually ran, error or not.
func playWithMPV(mpvPath string, streamURLs []string, opts PlaybackOptions) (*PlayOutcome, error) {
	if mpvPath == "" {
		mpvPath = "mpv"
	}

	// Check if mpv is available
	if _, err := exec.LookPath(mpvPath); err != nil {
		return nil, fmt.Errorf("mpv not found in PATH. Please install mpv or specify the path in config")
	}

	// Build mpv command using buildMPVArgs
	args := buildMPVArgs(streamURLs, opts.SocketPath, opts.StartPos, opts.Fullscreen, opts.Screen, opts.Subtitles...)
	var prefix []string
	if menu := prepareMPVMenu(mpvPath); menu != "" {
		// The right-click menu (see mpvMenuConf); without it mpv shows its own.
		// mpv reads the file once the first video starts, and this function
		// blocks until mpv exits, so the file is removed on the way out.
		defer os.Remove(menu)
		prefix = append(prefix, mpvMenuArg(menu))
	}
	if opts.Screen != nil && len(opts.Screen.ScriptOpts) > 0 {
		// Tab moves playback to the next monitor (see mpvScreensScript).
		if screensScript := writeMPVScript("goplexcli-mpv-screens-*.lua", mpvScreensScript); screensScript != "" {
			defer os.Remove(screensScript)
			screenPrefix := append([]string{"--script=" + screensScript}, opts.Screen.ScriptOpts...)
			prefix = append(screenPrefix, prefix...)
		}
	}
	if len(prefix) > 0 {
		args = append(prefix, args...)
	}

	cmd := exec.Command(mpvPath, args...)

	// mpv writes file-open errors to stdout on some builds and stderr on others.
	tail := &outputTail{}
	cmd.Stdin = nil
	cmd.Stdout = tail
	cmd.Stderr = tail

	// On Windows, prevent a stray console window from appearing when launched
	// from a GUI app (or via a console-mode shim). No-op on other platforms.
	// mpv's own video window is unaffected.
	configureMPVProc(cmd)

	// Start mpv
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start mpv: %w", err)
	}

	// Wait for mpv to finish. Exit codes 1-3 are mpv's documented failure
	// modes and a signal death is a crash; any other exit counts as the user
	// ending playback and is not an error — but the outcome still carries the
	// diagnostics.
	waitErr := cmd.Wait()
	outcome := &PlayOutcome{ErrorLine: errorLineFromOutput(tail.Lines())}
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			outcome.ExitCode = ee.ExitCode()
			if sig := exitSignal(ee); sig != "" {
				outcome.Signal = sig
				return outcome, &PlaybackError{ExitCode: -1, Signal: sig, Detail: outcome.ErrorLine}
			}
			if code := ee.ExitCode(); code >= 1 && code <= 3 {
				return outcome, &PlaybackError{ExitCode: code, Detail: outcome.ErrorLine}
			}
		}
	}
	return outcome, nil
}

// Play launches MPV to play the given URL.
// This is a convenience function that uses the default player.
func Play(streamURL, mpvPath string) error {
	_, err := playWithMPV(mpvPath, []string{streamURL}, PlaybackOptions{})
	return err
}

// PlayMultiple launches MPV to play multiple URLs sequentially.
// This is a convenience function that uses the default player.
func PlayMultiple(streamURLs []string, mpvPath string) error {
	if len(streamURLs) == 0 {
		return fmt.Errorf("no stream URLs provided")
	}

	_, err := playWithMPV(mpvPath, streamURLs, PlaybackOptions{})
	return err
}

// PlayMultipleWithOptions launches MPV with custom options and reports how the
// run ended. The outcome is non-nil whenever mpv actually ran, error or not.
func PlayMultipleWithOptions(streamURLs []string, mpvPath string, opts PlaybackOptions) (*PlayOutcome, error) {
	if len(streamURLs) == 0 {
		return nil, fmt.Errorf("no stream URLs provided")
	}
	return playWithMPV(mpvPath, streamURLs, opts)
}

// IsAvailable checks if MPV is available on the system.
// This is a convenience function for checking availability.
func IsAvailable(mpvPath string) bool {
	if mpvPath == "" {
		mpvPath = "mpv"
	}

	_, err := exec.LookPath(mpvPath)
	return err == nil
}

// GetDefaultPath returns the default MPV path for the current platform.
func GetDefaultPath() string {
	switch runtime.GOOS {
	case "windows":
		return "mpv.exe"
	default:
		return "mpv"
	}
}

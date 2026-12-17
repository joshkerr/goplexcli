package player

import (
	_ "embed"
	"fmt"
	"os"
	"runtime"
)

// Which screen mpv plays on, and moving playback between screens with Tab.
//
// mpv is told which screen to open and fullscreen on, and when there is more
// than one monitor a Lua script is loaded that moves playback to the next
// monitor when Tab is pressed. Pinning playback to a screen also keeps a new
// mpv window from being handed to another monitor by the OS, or fullscreened
// across a DPI boundary when monitors use different scale factors.

// mpvScreensScript is the Lua script that moves playback to the next monitor
// on Tab. Loaded only when there is more than one monitor.
//
//go:embed mpv_screens.lua
var mpvScreensScript string

// ScreenAny leaves the screen choice to mpv.
const ScreenAny = -1

// PinScreen says whether mpv is told which screen to open on from the app's
// current monitor. Windows only by default: mpv and Wails both number screens
// in EnumDisplayMonitors order, so the indices line up. Elsewhere the
// numbering is not verified to match, and the mixed-DPI placement race this
// guards against has only been seen on Windows.
var PinScreen = runtime.GOOS == "windows"

// Screen is one monitor as the platform reports it: enough to choose a screen
// by number and label it in settings.
type Screen struct {
	Primary bool
	Current bool
	Width   int
	Height  int
}

// ScreenPlan is the result of choosing where mpv plays: the screen mpv opens
// on (ScreenAny leaves the choice to mpv) and the script options that tell
// the next-screen script how many monitors there are and where playback
// starts.
type ScreenPlan struct {
	Screen     int
	ScriptOpts []string
}

// PlanScreen picks the screen mpv opens on and the script options for the
// next-screen script (see mpvScreensScript).
//
// chosen is the user's "Play on" setting: N pins playback to screen N on
// every platform (mpv and the platform both number screens in the OS's own
// order; on macOS both use [NSScreen screens]). 0, or a screen that is no
// longer connected, follows the app's window. When unpinned and more than one
// monitor exists, the start is the app's current monitor: mpv opens on the
// screen with the key window, which is the app the user just clicked play in,
// and the script checks that guess on its first move.
func PlanScreen(screens []Screen, pin bool, chosen int) ScreenPlan {
	current := currentScreenIndex(screens)
	screen := ScreenAny
	switch {
	case chosen >= 1 && chosen <= len(screens):
		screen = chosen - 1
		current = screen
	case pin:
		screen = current
	}
	if len(screens) < 2 {
		return ScreenPlan{Screen: screen}
	}
	start, known := current, screen != ScreenAny
	if start == ScreenAny {
		start = 0
	}
	// One pair per flag: -append takes a single key=value, commas and all.
	scriptOpts := []string{
		fmt.Sprintf("--script-opts-append=goplexcli-screens=%d", len(screens)),
		fmt.Sprintf("--script-opts-append=goplexcli-screen=%d", start),
	}
	if known {
		scriptOpts = append(scriptOpts, "--script-opts-append=goplexcli-screen-known=yes")
	}
	return ScreenPlan{Screen: screen, ScriptOpts: scriptOpts}
}

// currentScreenIndex picks the screen flagged current, or ScreenAny.
func currentScreenIndex(screens []Screen) int {
	for i, s := range screens {
		if s.Current {
			return i
		}
	}
	return ScreenAny
}

// writeMPVScript writes one Lua script to a private temp file named after
// pattern and returns its path, or "" if it could not be written.
func writeMPVScript(pattern, body string) string {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return ""
	}
	_, werr := f.WriteString(body)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(f.Name())
		return ""
	}
	return f.Name()
}

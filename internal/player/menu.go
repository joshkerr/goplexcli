package player

import (
	"context"
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// mpvMenuConf is the right-click context menu every mpv run gets (mpv 0.42
// and later). It is mpv 0.42's own etc/menu.conf with the items that fight
// goplexcli's playback tracking taken out:
//
//   - Open → Clipboard / History / Watch later: they load files that are not
//     Plex items, and the progress tracker maps playlist-pos to the Plex item
//     it launched, so progress would be recorded against the wrong title.
//   - Shuffle / Unshuffle: reorder the playlist under that same mapping.
//   - Loop file / Loop playlist: a looping file never reaches end-of-file, so
//     it is never marked watched, and a looping queue wraps around.
//   - Quit and save position: mpv's watch-later resume competes with the
//     Plex resume position.
//
// The format has no comment syntax, so the provenance lives here. When
// refreshing it from a newer mpv, re-apply the same removals. gowebdav ships
// the same file (gui/mpv_menu.conf) for the same reasons.
//
//go:embed mpv_menu.conf
var mpvMenuConf string

// mpvMenuMinMinor is the first mpv 0.x release whose select.lua reads
// menu_conf_path. Older builds would log an "unknown key" warning for it,
// which could then surface as a failed playback's stderr detail.
const mpvMenuMinMinor = 42

var mpvVersionPattern = regexp.MustCompile(`\bmpv v?(\d+)\.(\d+)`)

// parseMPVVersion pulls major.minor out of `mpv --version` output
// ("mpv v0.42.0 Copyright ...", "mpv v0.42.0-12-gabc123 ...", "mpv 0.43.0-dev").
func parseMPVVersion(out string) (major, minor int, ok bool) {
	m := mpvVersionPattern.FindStringSubmatch(out)
	if m == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	return major, minor, true
}

// mpvSupportsMenuConf reports whether a `mpv --version` output is from a
// build that takes a custom menu.conf path.
func mpvSupportsMenuConf(versionOut string) bool {
	major, minor, ok := parseMPVVersion(versionOut)
	return ok && (major > 0 || minor >= mpvMenuMinMinor)
}

// mpvMenuSupport caches the version probe per binary. The key includes size
// and mtime, so upgrading mpv while the app runs is noticed on the next play.
var mpvMenuSupport struct {
	sync.Mutex
	key string
	ok  bool
}

// binarySupportsMenuConf runs `mpv --version` once per binary and reports
// whether it takes a custom menu.conf. Any probe failure means no: mpv then
// shows its own stock menu, which is never worth failing a playback over.
func binarySupportsMenuConf(mpv string) bool {
	st, err := os.Stat(mpv)
	if err != nil {
		return false
	}
	key := mpv + "|" + strconv.FormatInt(st.Size(), 10) + "|" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	mpvMenuSupport.Lock()
	defer mpvMenuSupport.Unlock()
	if mpvMenuSupport.key == key {
		return mpvMenuSupport.ok
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, mpv, "--version")
	configureMPVProc(cmd)
	out, err := cmd.Output()
	ok := err == nil && mpvSupportsMenuConf(string(out))
	mpvMenuSupport.key, mpvMenuSupport.ok = key, ok
	return ok
}

// mpvConfigDirs lists the directories mpv may read its user config from
// (mpv(1), FILES). With MPV_HOME set, that is the only one.
func mpvConfigDirs(mpv string) []string {
	if h := os.Getenv("MPV_HOME"); h != "" {
		return []string{h}
	}
	var dirs []string
	if runtime.GOOS == "windows" {
		dirs = append(dirs, filepath.Join(filepath.Dir(mpv), "portable_config"))
		if appData := os.Getenv("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "mpv"))
		}
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		dirs = append(dirs, filepath.Join(x, "mpv"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".config", "mpv"), filepath.Join(home, ".mpv"))
	}
	return dirs
}

// userHasMPVMenu reports whether the user keeps their own menu.conf, which
// then wins over goplexcli's: someone who customised their menu keeps it.
func userHasMPVMenu(dirs []string) bool {
	for _, dir := range dirs {
		if st, err := os.Stat(filepath.Join(dir, "menu.conf")); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

// prepareMPVMenu writes this run's menu.conf to a private temp file and
// returns its path, or "" when mpv should keep its own menu: mpv not found,
// a build too old to take one, a user menu.conf, or an unwritable temp dir.
// mpvPath may be a bare name ("mpv"); it is resolved through PATH.
func prepareMPVMenu(mpvPath string) string {
	mpv, err := exec.LookPath(mpvPath)
	if err != nil {
		return ""
	}
	if abs, err := filepath.Abs(mpv); err == nil {
		mpv = abs
	}
	if userHasMPVMenu(mpvConfigDirs(mpv)) || !binarySupportsMenuConf(mpv) {
		return ""
	}
	f, err := os.CreateTemp("", "goplexcli-mpv-menu-*.conf")
	if err != nil {
		return ""
	}
	_, werr := f.WriteString(mpvMenuConf)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(f.Name())
		return ""
	}
	return f.Name()
}

// mpvMenuArg points mpv's select.lua at a menu.conf. -append adds the one
// key without replacing script-opts the user set in their own mpv.conf, as
// a plain --script-opts would.
func mpvMenuArg(path string) string {
	return "--script-opts-append=select-menu_conf_path=" + path
}

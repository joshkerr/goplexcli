package player

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMPVSupportsMenuConf(t *testing.T) {
	cases := map[string]bool{
		"mpv v0.42.0 Copyright © 2000-2026 mpv/MPlayer/mplayer2 projects": true,
		"mpv v0.42.1-12-gabc1234 Copyright":                               true,
		"mpv 0.43.0-dev":                                                  true,
		"mpv v1.0.0 Copyright":                                            true,
		"mpv v0.41.0 Copyright © 2000-2025 mpv/MPlayer/mplayer2 projects": false,
		"mpv v0.39.0":    false,
		"":               false,
		"something else": false,
	}
	for out, want := range cases {
		if got := mpvSupportsMenuConf(out); got != want {
			t.Errorf("mpvSupportsMenuConf(%q) = %v, want %v", out, got, want)
		}
	}
}

func TestUserHasMPVMenu(t *testing.T) {
	empty, withMenu := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(withMenu, "menu.conf"), []byte("&Quit\tquit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if userHasMPVMenu([]string{empty, filepath.Join(empty, "missing")}) {
		t.Error("no menu.conf anywhere, but reported one")
	}
	if !userHasMPVMenu([]string{empty, withMenu}) {
		t.Error("menu.conf in a later config dir was missed")
	}
}

func TestMPVConfigDirsHonorsMPVHome(t *testing.T) {
	t.Setenv("MPV_HOME", "/custom/mpv")
	if dirs := mpvConfigDirs("/usr/bin/mpv"); len(dirs) != 1 || dirs[0] != "/custom/mpv" {
		t.Errorf("MPV_HOME set: dirs = %v, want only it", dirs)
	}
}

func TestMPVMenuArgAppends(t *testing.T) {
	// A plain --script-opts would wipe the user's own script-opts.
	if got := mpvMenuArg("/tmp/m.conf"); got != "--script-opts-append=select-menu_conf_path=/tmp/m.conf" {
		t.Errorf("mpvMenuArg = %q", got)
	}
}

// TestMPVMenuConfShape checks the embedded menu against the rules of mpv's
// select.lua parser, so a bad edit fails here instead of as an on-screen
// "menu.conf is malformed" in the player.
func TestMPVMenuConfShape(t *testing.T) {
	if !strings.HasSuffix(mpvMenuConf, "\n") {
		t.Fatal("menu.conf must end in a newline: the parser drops an unterminated last line")
	}
	lines := strings.Split(strings.TrimSuffix(mpvMenuConf, "\n"), "\n")
	prevIndent, prevIsSubmenu := 0, false
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			if line != "" {
				t.Errorf("line %d: separator lines must be truly empty", i+1)
			}
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, "\t"))
		if indent > prevIndent && !prevIsSubmenu {
			t.Errorf("line %d (%q): indented without a submenu parent", i+1, line)
		}
		fields := nonEmptyTabFields(strings.TrimLeft(line, "\t"))
		prevIndent = indent
		// An item with no command (or only state fields) opens a submenu.
		prevIsSubmenu = len(fields) == 1 || isMenuStateField(fields[1])
	}

	// The items this app takes out of mpv's stock menu must stay out.
	for _, banned := range []string{"quit-watch-later", "loop-file", "loop-playlist", "playlist-shuffle", "select-watch-later", "select-watch-history", "loadfile"} {
		if strings.Contains(mpvMenuConf, banned) {
			t.Errorf("menu.conf contains %q, which conflicts with playback tracking", banned)
		}
	}
	// And the everyday ones must still be there.
	for _, kept := range []string{"$tracks", "$sub-tracks", "$audio-tracks", "$chapters", "playlist-next", "\tquit\n"} {
		if !strings.Contains(mpvMenuConf, kept) {
			t.Errorf("menu.conf lost %q", kept)
		}
	}
}

func isMenuStateField(f string) bool {
	for _, p := range []string{"checked=", "disabled=", "hidden="} {
		if strings.HasPrefix(f, p) {
			return true
		}
	}
	return false
}

func nonEmptyTabFields(s string) []string {
	var out []string
	for _, f := range strings.Split(s, "\t") {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

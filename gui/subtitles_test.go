package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/plex"
	"github.com/joshkerr/goplexcli/internal/subtitles"
)

func TestSubtitleChoice(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOPLEXCLI_CONFIG_DIR", root)
	items := []plex.MediaItem{{Key: "ep1", Type: "episode", ServerURL: "https://one"}, {Key: "ep2", Type: "episode", ServerURL: "https://one"}}
	app := &App{mediaCache: &cache.Cache{Media: items}}
	if err := app.SaveSubtitleKey(" test "); err != nil || subtitleKey() != "test" {
		t.Fatal("key not saved")
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(root, "opensubtitles.key"))
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatal("insecure key permissions")
		}
	}
	file := filepath.Join(root, "subtitles", "42.srt")
	if err := writeSubtitleFile(file, []byte("1\n00:00:01,000 --> 00:00:03,000\nTest\n")); err != nil {
		t.Fatal(err)
	}
	match := subtitles.Match{FileID: 42, Language: "en"}
	if err := app.SelectSubtitle("ep1", match); err != nil {
		t.Fatal(err)
	}
	if got, path := selectedSubtitle(&items[0]); got != match || path != file {
		t.Errorf("missing selection: %+v %q", got, path)
	}
	other := items[0]
	other.ServerURL = "https://two"
	for _, it := range []*plex.MediaItem{&items[1], &other} {
		if _, path := selectedSubtitle(it); path != "" {
			t.Error("selection leaked to another video")
		}
	}
	subs := [][]string{{file}}
	closeRelay, err := relayPlayback([]string{"http://example.com/movie"}, subs)
	if err != nil {
		t.Fatal(err)
	}
	closeRelay()
	if subs[0][0] != file {
		t.Error("mpv retry lost the local subtitle")
	}
	if err := app.SelectSubtitle("ep1", subtitles.Match{}); err != nil {
		t.Fatal(err)
	}
	if _, path := selectedSubtitle(&items[0]); path != "" {
		t.Error("automatic did not clear selection")
	}
}

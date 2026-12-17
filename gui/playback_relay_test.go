package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/player"
	"github.com/joshkerr/goplexcli/internal/plex"
)

func TestPlaybackRelay(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("X-Plex-Token") != "secret" || r.Header.Get("Cookie") != "" {
			t.Error("lost upstream token or forwarded local credentials")
		}
		switch r.URL.Path {
		case "/video":
			http.ServeContent(w, r, "video.mp4", time.Time{}, strings.NewReader("0123456789"))
		case "/Show 1.en.srt":
			_, _ = io.WriteString(w, "subtitle")
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	streams := []string{upstream.URL + "/video?X-Plex-Token=secret"}
	subs := [][]string{{upstream.URL + "/Show%201.en.srt?X-Plex-Token=secret"}}
	closeRelay, err := relayPlayback(streams, subs)
	if err != nil {
		t.Fatal(err)
	}
	defer closeRelay()
	if !strings.HasSuffix(subs[0][0], "/Show%201.en.srt") {
		t.Fatal("subtitle filename lost")
	}
	for _, tc := range []struct {
		method, url, seek string
		status            int
		body              string
	}{
		{"GET", streams[0], "bytes=3-6", 206, "3456"},
		{"HEAD", streams[0], "", 200, ""},
		{"GET", subs[0][0], "", 200, "subtitle"},
		{"GET", streams[0] + "/unknown", "", 404, ""},
		{"POST", streams[0], "", 404, ""},
	} {
		if !strings.HasPrefix(tc.url, "http://127.0.0.1:") || strings.Contains(tc.url, "secret") {
			t.Fatal("expected an opaque loopback URL")
		}
		req, err := http.NewRequest(tc.method, tc.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Cookie", "local=only")
		if tc.seek != "" {
			req.Header.Set("Range", tc.seek)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != tc.status || (tc.status != 404 && string(body) != tc.body) {
			t.Errorf("%s %s: got %d %q, %v", tc.method, tc.url, resp.StatusCode, body, err)
		}
		if tc.seek != "" && resp.Header.Get("Content-Range") != "bytes 3-6/10" {
			t.Error("lost seek range")
		}
	}
}

func TestMacPlaybackRetry(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS playback fallback")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"Media":[{"Part":[{"key":"/video",
			"Stream":[{"streamType":3,"key":"/Show.en.srt"}]}]}]}]}}`)
	}))
	defer server.Close()

	for _, tc := range []struct {
		name, first, second string
		attempts, wantCode  int
	}{
		{"retry startup failure", "2", "0", 2, 0},
		{"persistent failure", "2", "2", 2, 2},
		{"user quit", "0", "2", 1, 0},
		{"partial playlist", "3", "0", 1, 3},
		{"fatal error", "1", "0", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("MPV_HOME", dir)
			stub := filepath.Join(dir, "mpv")
			script := `#!/bin/sh
[ "$1" = "--version" ] && exit 0
echo "$*" >> "$MPV_HOME/attempts"
if [ -f "$MPV_HOME/tried" ]; then exit ` + tc.second + `; fi
touch "$MPV_HOME/tried"
exit ` + tc.first + "\n"
			if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			item := plex.MediaItem{Key: "/item", ServerURL: server.URL, ViewOffset: 123000}
			app := &App{cfg: &config.Config{MPVPath: stub, PlexToken: "secret"}, mediaCache: &cache.Cache{Media: []plex.MediaItem{item}}}
			err := app.Play([]string{item.Key}, true)
			var failure *player.PlaybackError
			if tc.wantCode == 0 && err != nil || tc.wantCode != 0 && (!errors.As(err, &failure) || failure.ExitCode != tc.wantCode) {
				t.Fatalf("Play returned %v, want exit %d", err, tc.wantCode)
			}
			data, err := os.ReadFile(filepath.Join(dir, "attempts"))
			if err != nil {
				t.Fatal(err)
			}
			attempts := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(attempts) != tc.attempts || !strings.Contains(attempts[0], server.URL+"/video") {
				t.Fatalf("unexpected launches: %q", attempts)
			}
			for _, args := range attempts {
				for _, flag := range []string{"--start=123", "--no-fs", "--autofit=100%x100%", "--sub-files-append=", "Show.en.srt"} {
					if !strings.Contains(args, flag) {
						t.Errorf("missing %q in %s", flag, args)
					}
				}
			}
			if len(attempts) == 2 && (strings.Contains(attempts[1], "secret") || strings.Count(attempts[1], "http://127.0.0.1:") != 2) {
				t.Fatal("retry must relay both video and subtitles")
			}
		})
	}
}

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/dlengine"
)

func TestRemoteCallServerFallbackAndSticky(t *testing.T) {
	resetRemoteActive()
	defer resetRemoteActive()

	dead := httptest.NewServer(http.NewServeMux())
	deadURL := dead.URL
	dead.Close()

	fallbackHits := 0
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer fallback.Close()

	rs := config.RemoteServer{
		Name:        "TheVault",
		URL:         deadURL,
		FallbackURL: fallback.URL,
		Token:       "tok",
		Enabled:     true,
	}

	var jobs []dlengine.Progress
	if err := remoteGetServer(context.Background(), rs, "/api/v1/downloads", &jobs); err != nil {
		t.Fatalf("first remoteGetServer failed: %v", err)
	}
	if cands := remoteCandidates(rs); len(cands) != 2 || cands[0] != fallback.URL {
		t.Fatalf("expected fallback to become sticky first candidate, got %v", cands)
	}
	if err := remoteGetServer(context.Background(), rs, "/api/v1/downloads", &jobs); err != nil {
		t.Fatalf("second remoteGetServer failed: %v", err)
	}
	if fallbackHits != 2 {
		t.Errorf("fallbackHits = %d, want 2", fallbackHits)
	}
}

func TestRemoteCallServerDoesNotFailoverOnAuthError(t *testing.T) {
	resetRemoteActive()
	defer resetRemoteActive()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer primary.Close()

	fallbackHits := 0
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits++
		_, _ = w.Write([]byte(`[]`))
	}))
	defer fallback.Close()

	rs := config.RemoteServer{
		Name:        "TheVault",
		URL:         primary.URL,
		FallbackURL: fallback.URL,
		Token:       "wrong",
		Enabled:     true,
	}
	var jobs []dlengine.Progress
	err := remoteGetServer(context.Background(), rs, "/api/v1/downloads", &jobs)
	if err == nil || err.Error() != "unauthorized" {
		t.Fatalf("err = %v, want unauthorized", err)
	}
	if fallbackHits != 0 {
		t.Errorf("fallbackHits = %d, want 0", fallbackHits)
	}
}

func TestTestRemoteServerWithFallback(t *testing.T) {
	makeDaemon := func(name string) *httptest.Server {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v1/ping", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"` + name + `","version":"0.4.0","platform":"linux/amd64"}`))
		})
		mux.HandleFunc("GET /api/v1/downloads", func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer good" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"bad token"}`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		})
		return httptest.NewServer(mux)
	}

	app := &App{}
	live1 := makeDaemon("TheVault")
	defer live1.Close()
	live2 := makeDaemon("TheVault")
	defer live2.Close()

	dead := httptest.NewServer(http.NewServeMux())
	deadURL := dead.URL
	dead.Close()

	if got := app.TestRemoteServer(live1.URL, live2.URL, "good"); !got.Online || got.Error != "" || got.Note != "primary + fallback" {
		t.Errorf("both online: got %+v", got)
	}
	if got := app.TestRemoteServer(deadURL, live2.URL, "good"); !got.Online || got.Error != "" || got.Note != "via fallback" {
		t.Errorf("fallback only: got %+v", got)
	}
	if got := app.TestRemoteServer(live1.URL, deadURL, "good"); !got.Online || got.Error != "" || got.Note != "primary ok; fallback unreachable" {
		t.Errorf("primary only: got %+v", got)
	}
	if got := app.TestRemoteServer(live1.URL, live2.URL, "wrong"); !got.Online || got.Error != "bad token" {
		t.Errorf("bad token: got %+v", got)
	}
}

func TestRemoteGetHappyEyeballsRacesBlackholedPrimary(t *testing.T) {
	resetRemoteActive()
	defer resetRemoteActive()

	release := make(chan struct{})
	defer close(release)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer primary.Close()

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer fallback.Close()

	rs := config.RemoteServer{
		Name:        "TheVault",
		URL:         primary.URL,
		FallbackURL: fallback.URL,
		Token:       "tok",
		Enabled:     true,
	}

	var jobs []dlengine.Progress
	ctx, cancel := context.WithTimeout(context.Background(), 2*remoteFailoverTimeout)
	defer cancel()
	if err := remoteGetServer(ctx, rs, "/api/v1/downloads", &jobs); err != nil {
		t.Fatalf("remoteGetServer failed: %v", err)
	}
	if cands := remoteCandidates(rs); len(cands) != 2 || cands[0] != fallback.URL {
		t.Fatalf("expected fallback sticky after Happy Eyeballs win, got %v", cands)
	}
}

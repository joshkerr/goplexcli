package lumen

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestWatchlistFetchAndCaching(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/web/api/watchlist" {
			http.NotFound(w, r)
			return
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != "josh" || p != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"updatedAt": 1700000000000,
			"items": []map[string]any{
				{"title": "Boston\u00a0Strangler", "year": "2023", "tmdbId": 881164},
				{"title": "The Pledge", "year": "2001"},
			},
		})
	}))
	defer srv.Close()

	c := NewClient(Options{
		URL:         srv.URL,
		User:        "josh",
		Pass:        "secret",
		PositiveTTL: 5 * time.Second,
	})

	entries, avail := c.Watchlist(context.Background())
	if !avail || len(entries) != 2 || entries[0].Title != "Boston\u00a0Strangler" || entries[1].Year != "2001" {
		t.Fatalf("first fetch: avail=%v entries=%+v", avail, entries)
	}
	// Second call within TTL must hit cache.
	entries2, avail2 := c.Watchlist(context.Background())
	if !avail2 || len(entries2) != 2 {
		t.Fatalf("cached fetch: avail=%v entries=%+v", avail2, entries2)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream hit, got %d", hits.Load())
	}
}

func TestWatchlistAutoDetectsLocalConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "localuser" || p != "localpass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"updatedAt":1,"items":[{"title":"Heat","year":"1995"}]}`))
	}))
	defer srv.Close()

	parsed, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	raw, _ := json.Marshal(map[string]any{
		"port":     port,
		"username": "localuser",
		"password": "localpass",
	})
	if err := os.WriteFile(cfgPath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	c := NewClient(Options{LocalConfigPath: cfgPath})
	entries, avail := c.Watchlist(context.Background())
	if !avail || len(entries) != 1 || entries[0].Title != "Heat" {
		t.Fatalf("autodetect: avail=%v entries=%+v", avail, entries)
	}
}

func TestWatchlistDisabledAndUnreachable(t *testing.T) {
	off := NewClient(Options{URL: "off"})
	if entries, avail := off.Watchlist(context.Background()); avail || len(entries) != 0 {
		t.Fatalf("off client should report unavailable: avail=%v entries=%+v", avail, entries)
	}

	// Closed test server simulates Lumen not running.
	srv := httptest.NewServer(http.NotFoundHandler())
	closedURL := srv.URL
	srv.Close()

	down := NewClient(Options{URL: closedURL, NegativeTTL: 5 * time.Second})
	if entries, avail := down.Watchlist(context.Background()); avail || len(entries) != 0 {
		t.Fatalf("down server should report unavailable: avail=%v entries=%+v", avail, entries)
	}
}

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func useTempConfigDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
}

func TestPosterCacheResizesHidesTokenAndReusesDisk(t *testing.T) {
	useTempConfigDir(t)
	var requests atomic.Int32
	plexServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/photo/:/transcode" {
			t.Errorf("path = %q", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("width") != "320" || q.Get("height") != "480" {
			t.Errorf("dimensions = %sx%s", q.Get("width"), q.Get("height"))
		}
		if q.Get("url") != "/library/metadata/1/thumb/2" {
			t.Errorf("url = %q", q.Get("url"))
		}
		if q.Get("X-Plex-Token") != "secret-token" {
			t.Errorf("token missing from Plex request")
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("fake-jpeg"))
	}))
	defer plexServer.Close()

	cache := newPosterCache(plexServer.Client())
	path := cache.register(posterSource{
		ServerURL: plexServer.URL,
		ThumbPath: "/library/metadata/1/thumb/2",
		Token:     "secret-token",
		Width:     320,
		Height:    480,
	})
	if strings.Contains(path, "secret-token") || !strings.HasPrefix(path, "/posters/") {
		t.Fatalf("unsafe poster path %q", path)
	}

	for range 2 {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		res := httptest.NewRecorder()
		cache.serve(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %q", res.Code, res.Body.String())
		}
		if got := res.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
			t.Errorf("Cache-Control = %q", got)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("Plex requests = %d, want 1", got)
	}
}

func TestPosterCacheDeduplicatesConcurrentMisses(t *testing.T) {
	useTempConfigDir(t)
	var requests atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{})
	plexServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("image"))
	}))
	defer plexServer.Close()

	cache := newPosterCache(plexServer.Client())
	path := cache.register(posterSource{ServerURL: plexServer.URL, ThumbPath: "/thumb", Width: 320, Height: 480})
	done := make(chan int, 2)
	for range 2 {
		go func() {
			res := httptest.NewRecorder()
			cache.serve(res, httptest.NewRequest(http.MethodGet, path, nil))
			done <- res.Code
		}()
	}
	<-started
	close(release)
	for range 2 {
		if code := <-done; code != http.StatusOK {
			t.Fatalf("status = %d", code)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("Plex requests = %d, want 1", got)
	}
}

func TestPosterCacheWarmAllCrawlsAndSkipsCached(t *testing.T) {
	useTempConfigDir(t)
	var requests atomic.Int32
	plexServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("image"))
	}))
	defer plexServer.Close()

	cache := newPosterCache(plexServer.Client())
	urls := make([]string, 0, 10)
	for i := range 10 {
		urls = append(urls, cache.register(posterSource{
			ServerURL: plexServer.URL,
			ThumbPath: fmt.Sprintf("/thumb/%d", i),
			Width:     320,
			Height:    480,
		}))
	}

	cache.warmAll(urls)
	if got := requests.Load(); got != 10 {
		t.Fatalf("Plex requests after first crawl = %d, want 10", got)
	}
	for _, u := range urls {
		path, err := cache.cachedPath(posterIDFromURL(u))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("poster %s not cached: %v", u, err)
		}
	}

	// A re-crawl over the same set is all stats, no re-fetches.
	cache.warmAll(urls)
	if got := requests.Load(); got != 10 {
		t.Fatalf("Plex requests after re-crawl = %d, want 10", got)
	}
}

func TestPosterCacheRejectsNonImages(t *testing.T) {
	useTempConfigDir(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("not an image"))
	}))
	defer server.Close()

	cache := newPosterCache(server.Client())
	path := cache.register(posterSource{ServerURL: server.URL, ThumbPath: "/thumb", Width: 320, Height: 480})
	res := httptest.NewRecorder()
	cache.serve(res, httptest.NewRequest(http.MethodGet, path, nil))
	if res.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadGateway)
	}

	dir, err := cache.cachedPath(strings.TrimPrefix(path, "/posters/"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Clean(dir)); !os.IsNotExist(err) {
		t.Fatalf("invalid response was cached: %v", err)
	}
}

func TestPosterCacheFailureBackoff(t *testing.T) {
	useTempConfigDir(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	cache := newPosterCache(server.Client())
	path := cache.register(posterSource{ServerURL: server.URL, ThumbPath: "/thumb", Width: 320, Height: 480})
	for range 3 {
		res := httptest.NewRecorder()
		cache.serve(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want %d", res.Code, http.StatusBadGateway)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("Plex requests = %d, want 1 (failure backoff)", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func imageResponse(r *http.Request, body []byte) *http.Response {
	return &http.Response{Status: "200 OK", StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/jpeg"}}, Body: io.NopCloser(strings.NewReader(string(body))), Request: r}
}

func TestPosterCacheFetchesLocalTMDBThumbsDirectly(t *testing.T) {
	useTempConfigDir(t)
	var gotURL string
	var gotToken string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotURL = r.URL.String()
		gotToken = r.URL.Query().Get("X-Plex-Token")
		return imageResponse(r, []byte("fake-jpeg")), nil
	})}
	cache := newPosterCache(client)
	// ServerURL is deliberately unreachable: the fetch must not contact it.
	path := cache.register(posterSource{ServerURL: "http://192.0.2.1:47822", ThumbPath: "/local/tmdb/w500/abc.jpg", Token: "secret-token", Width: 320, Height: 480})
	res := httptest.NewRecorder()
	cache.serve(res, httptest.NewRequest(http.MethodGet, path, nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", res.Code, res.Body.String())
	}
	if gotURL != "https://image.tmdb.org/t/p/w342/abc.jpg" {
		t.Errorf("fetch URL = %q, want TMDB w342 (smallest size covering 320x480)", gotURL)
	}
	if gotToken != "" {
		t.Errorf("token sent to TMDB: %q", gotToken)
	}
}

func TestPosterCacheRetriesTransportErrors(t *testing.T) {
	useTempConfigDir(t)
	attempts := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return nil, fmt.Errorf("connection refused")
		}
		return imageResponse(r, []byte("fake-jpeg")), nil
	})}
	cache := newPosterCache(client)
	path := cache.register(posterSource{ServerURL: "http://example.invalid", ThumbPath: "/library/metadata/1/thumb/2", Token: "t", Width: 320, Height: 480})
	res := httptest.NewRecorder()
	cache.serve(res, httptest.NewRequest(http.MethodGet, path, nil))
	if res.Code != http.StatusBadGateway {
		t.Fatalf("first status = %d, want %d", res.Code, http.StatusBadGateway)
	}
	res = httptest.NewRecorder()
	cache.serve(res, httptest.NewRequest(http.MethodGet, path, nil))
	if res.Code != http.StatusOK {
		t.Fatalf("second status = %d, want %d (transport errors must not back off)", res.Code, http.StatusOK)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
}

func TestPosterCacheLoopbackServer(t *testing.T) {
	useTempConfigDir(t)
	plexServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("image"))
	}))
	defer plexServer.Close()

	cache := newPosterCache(plexServer.Client())
	if err := cache.start(); err != nil {
		t.Fatal(err)
	}
	defer cache.close(context.Background())
	posterURL := cache.register(posterSource{ServerURL: plexServer.URL, ThumbPath: "/thumb", Width: 320, Height: 480})
	if !strings.HasPrefix(posterURL, "http://127.0.0.1:") {
		t.Fatalf("poster URL is not loopback: %q", posterURL)
	}
	resp, err := http.Get(posterURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestPosterCacheFallbackURL(t *testing.T) {
	useTempConfigDir(t)
	dead := httptest.NewServer(http.NewServeMux())
	deadURL := dead.URL
	dead.Close()

	var hits atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("fallback-jpeg"))
	}))
	defer fallback.Close()

	cache := newPosterCache(fallback.Client())
	path := cache.register(posterSource{
		ServerURL:   deadURL,
		FallbackURL: fallback.URL,
		ThumbPath:   "/library/metadata/1/thumb/2",
		Token:       "tok",
		Width:       320,
		Height:      480,
	})
	res := httptest.NewRecorder()
	cache.serve(res, httptest.NewRequest(http.MethodGet, path, nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.Code)
	}
	if hits.Load() != 1 {
		t.Fatalf("fallback hits = %d, want 1", hits.Load())
	}
}

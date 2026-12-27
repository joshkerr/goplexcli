package lansync

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/plex"
)

func TestServeCacheETag304AndPrecompressedContentLength(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOPLEXCLI_CONFIG_DIR", dir)

	c := &cache.Cache{
		Media: []plex.MediaItem{
			{Key: "/library/metadata/1", Title: "Dune", Type: "movie", ServerName: "Vault"},
		},
	}
	if err := c.Save(); err != nil {
		t.Fatalf("cache.Save: %v", err)
	}

	srv := NewServer(CacheMetaFunc())
	if err := srv.StartOn(0); err != nil {
		t.Fatalf("StartOn: %v", err)
	}
	defer srv.Close(context.Background())

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", srv.Port())
	resp, err := http.Get(baseURL + "/cache")
	if err != nil {
		t.Fatalf("GET /cache: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read /cache: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header on /cache")
	}
	cl, err := strconv.Atoi(resp.Header.Get("Content-Length"))
	if err != nil || cl != len(body) {
		t.Fatalf("Content-Length = %q, body len = %d", resp.Header.Get("Content-Length"), len(body))
	}

	// Verify body is valid gzip decoding back to cache JSON.
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	raw, err := io.ReadAll(gz)
	gz.Close()
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	var decoded cache.Cache
	if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded.Media) != 1 || decoded.Media[0].Title != "Dune" {
		t.Fatalf("unexpected decoded cache: %+v, err=%v", decoded, err)
	}

	// Conditional request with matching ETag returns 304 Not Modified.
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/cache", nil)
	req.Header.Set("If-None-Match", etag)
	resp304, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("conditional GET /cache: %v", err)
	}
	resp304.Body.Close()
	if resp304.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional status = %d, want 304", resp304.StatusCode)
	}
}

func TestServeCacheDeltaIncrementalAndFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOPLEXCLI_CONFIG_DIR", dir)

	t1 := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	t2 := t1.Add(5 * time.Minute)

	// Build a library large enough that 2 changes stays below 20% delta ratio.
	var baseMedia []plex.MediaItem
	for i := 1; i <= 20; i++ {
		baseMedia = append(baseMedia, plex.MediaItem{
			Key:        fmt.Sprintf("/library/metadata/%d", i),
			Title:      fmt.Sprintf("Movie %d", i),
			Type:       "movie",
			ServerName: "Vault",
		})
	}
	prev := &cache.Cache{Media: baseMedia, LastUpdated: t1}

	nextMedia := make([]plex.MediaItem, 0, len(baseMedia))
	// Remove item 1, update item 2, keep 3..20, add item 21.
	for _, it := range baseMedia[1:] {
		if it.Key == "/library/metadata/2" {
			it.Title = "Movie 2 Director's Cut"
		}
		nextMedia = append(nextMedia, it)
	}
	nextMedia = append(nextMedia, plex.MediaItem{
		Key: "/library/metadata/21", Title: "Movie 21", Type: "movie", ServerName: "Vault",
	})
	next := &cache.Cache{Media: nextMedia, LastUpdated: t2}

	srv := NewServer(func() Meta {
		return Meta{Count: len(next.Media), LastUpdated: next.LastUpdated}
	})
	srv.DeltaLog().RecordDiff(prev, next)

	if err := srv.StartOn(0); err != nil {
		t.Fatalf("StartOn: %v", err)
	}
	defer srv.Close(context.Background())

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", srv.Port())

	// 1. Incremental delta from t1 returns exact upserted (2 items) + removed (1 item).
	resp, err := http.Get(baseURL + "/cache/delta?since=" + t1.Format(time.RFC3339Nano))
	if err != nil {
		t.Fatalf("GET /cache/delta: %v", err)
	}
	var delta DeltaResponse
	if err := json.NewDecoder(resp.Body).Decode(&delta); err != nil {
		t.Fatalf("decode delta: %v", err)
	}
	resp.Body.Close()
	if delta.Full {
		t.Fatalf("expected incremental delta (Full=false), got Full=true")
	}
	if len(delta.Upserted) != 2 {
		t.Fatalf("Upserted = %d, want 2", len(delta.Upserted))
	}
	if len(delta.Removed) != 1 || delta.Removed[0] != "Vault/library/metadata/1" {
		t.Fatalf("Removed = %v, want [Vault/library/metadata/1]", delta.Removed)
	}

	// 2. Up-to-date `since == t2` returns empty incremental delta.
	resp, err = http.Get(baseURL + "/cache/delta?since=" + t2.Format(time.RFC3339Nano))
	if err != nil {
		t.Fatalf("GET /cache/delta up-to-date: %v", err)
	}
	var emptyDelta DeltaResponse
	_ = json.NewDecoder(resp.Body).Decode(&emptyDelta)
	resp.Body.Close()
	if emptyDelta.Full || len(emptyDelta.Upserted) != 0 || len(emptyDelta.Removed) != 0 {
		t.Fatalf("expected empty incremental delta, got %+v", emptyDelta)
	}

	// 3. Too-old `since` before recorded history returns Full=true fallback.
	tooOld := t1.Add(-1 * time.Hour)
	resp, err = http.Get(baseURL + "/cache/delta?since=" + tooOld.Format(time.RFC3339Nano))
	if err != nil {
		t.Fatalf("GET /cache/delta old: %v", err)
	}
	var fullDelta DeltaResponse
	_ = json.NewDecoder(resp.Body).Decode(&fullDelta)
	resp.Body.Close()
	if !fullDelta.Full {
		t.Fatalf("expected Full=true for too-old since, got %+v", fullDelta)
	}
}

func TestServeProgressLWWMerge(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOPLEXCLI_CONFIG_DIR", dir)

	var callbackApplied map[string]ProgressEntry
	srv := NewServer(CacheMetaFunc())
	store := srv.ProgressStore()
	store.Record("Vault/library/metadata/10", ProgressEntry{
		OffsetMs: 120_000, DurationMs: 600_000, UpdatedAt: 1000, Finished: false,
	})
	srv.ServeProgress(store, func(applied map[string]ProgressEntry) {
		callbackApplied = applied
	})

	if err := srv.StartOn(0); err != nil {
		t.Fatalf("StartOn: %v", err)
	}
	defer srv.Close(context.Background())

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", srv.Port())

	// Push one stale entry (ts 900, must be ignored) and one newer entry (ts 1100, must win).
	payload := ProgressSet{
		Version: 1,
		Items: map[string]ProgressEntry{
			"Vault/library/metadata/10": {OffsetMs: 60_000, DurationMs: 600_000, UpdatedAt: 900, Finished: false},
			"Vault/library/metadata/20": {OffsetMs: 300_000, DurationMs: 600_000, UpdatedAt: 1100, Finished: false},
		},
	}
	raw, _ := json.Marshal(payload)
	resp, err := http.Post(baseURL+"/progress", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("POST /progress: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST /progress status = %d, want 204", resp.StatusCode)
	}
	if len(callbackApplied) != 1 || callbackApplied["Vault/library/metadata/20"].OffsetMs != 300_000 {
		t.Fatalf("unexpected callbackApplied: %+v", callbackApplied)
	}

	// GET /progress should reflect both items with LWW winners.
	resp, err = http.Get(baseURL + "/progress")
	if err != nil {
		t.Fatalf("GET /progress: %v", err)
	}
	var merged ProgressSet
	if err := json.NewDecoder(resp.Body).Decode(&merged); err != nil {
		t.Fatalf("decode /progress: %v", err)
	}
	resp.Body.Close()
	if merged.Items["Vault/library/metadata/10"].OffsetMs != 120_000 {
		t.Errorf("stale entry overwrote newer progress: %+v", merged.Items["Vault/library/metadata/10"])
	}
	if merged.Items["Vault/library/metadata/20"].OffsetMs != 300_000 {
		t.Errorf("newer entry missing: %+v", merged.Items["Vault/library/metadata/20"])
	}
}

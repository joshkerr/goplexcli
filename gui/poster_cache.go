package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/libserver"
	"golang.org/x/sync/singleflight"
)

const (
	// posterCacheMaxBytes must comfortably hold an entire large library: at
	// ~40-60KB per 320x480 rendition, 10k+ items need several hundred MB, and a
	// cap below that makes prune evict posters that are about to be scrolled
	// back into view — re-transcoding them on Plex forever.
	posterCacheMaxBytes = int64(2 << 30)
	posterMaxImageBytes = int64(12 << 20)
	// warmConcurrency bounds how many posters are pre-fetched from Plex in
	// parallel. Warming runs on the Go client's own connection pool, independent
	// of the browser's ~6-connections-per-origin cap, so a comfortably higher
	// value lets a jump-scrolled window fill in parallel instead of trickling in
	// six at a time — while staying gentle enough not to flood Plex's transcoder.
	warmConcurrency = 12
	// Keep initial category previews separate from visible-window requests.
	warmAllConcurrency = 4
	// posterPruneCooldown prevents spawning a directory walk over 10k+ cached
	// poster files on every single poster fetch.
	posterPruneCooldown = 10 * time.Minute
)

type posterSource struct {
	ServerURL   string
	FallbackURL string
	ThumbPath   string
	Token       string
	Width       int
	Height      int
	// Raw fetches ThumbPath directly (instead of Plex /photo/:/transcode)
	// so transparent PNG assets such as clearLogo keep their alpha channel.
	Raw bool
}

type posterCache struct {
	client     *http.Client
	mu         sync.RWMutex
	sources    map[string]posterSource
	group      singleflight.Group
	warmSem    chan struct{}
	warmAllSem chan struct{}
	warmAllGen atomic.Int64
	pruning    atomic.Bool
	lastPruned atomic.Int64
	server     *http.Server
	baseURL    string

	// failures records when a Plex transcode fetch for a poster id failed.
	// Without it, a poster Plex always rejects is re-fetched on every serve
	// and warm, monopolizing the warm pool and starving other posters.
	failMu   sync.Mutex
	failures map[string]time.Time
}

func newPosterCache(client *http.Client) *posterCache {
	if client == nil || client == http.DefaultClient {
		// A dedicated transport with a larger idle-connection pool so the warm
		// worker pool reuses connections to Plex instead of re-handshaking on
		// every parallel transcode request.
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConns = 100
		transport.MaxIdleConnsPerHost = warmConcurrency + 4
		client = &http.Client{Timeout: 20 * time.Second, Transport: transport}
	}
	return &posterCache{
		client:     client,
		sources:    make(map[string]posterSource),
		warmSem:    make(chan struct{}, warmConcurrency),
		warmAllSem: make(chan struct{}, warmAllConcurrency),
	}
}

func (p *posterCache) register(source posterSource) string {
	identity := fmt.Sprintf("%s\x00%s\x00%d\x00%d", source.ServerURL, source.ThumbPath, source.Width, source.Height)
	if source.Raw {
		identity += "\x00raw"
	}
	sum := sha256.Sum256([]byte(identity))
	id := hex.EncodeToString(sum[:])
	p.mu.Lock()
	p.sources[id] = source
	baseURL := p.baseURL
	p.mu.Unlock()
	if baseURL == "" {
		return "/posters/" + id
	}
	return baseURL + "/posters/" + id
}

// start launches a loopback-only image server. Keeping posters outside the
// Wails asset middleware is important: Wails v2's external development asset
// handler is incompatible with custom middleware when used with Vite 5.
func (p *posterCache) start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server != nil {
		return nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/posters/", p.serve)
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	p.server = server
	p.baseURL = "http://" + listener.Addr().String()
	go func() {
		_ = server.Serve(listener)
	}()
	return nil
}

func (p *posterCache) close(ctx context.Context) {
	p.mu.Lock()
	server := p.server
	p.server = nil
	p.baseURL = ""
	p.mu.Unlock()
	if server != nil {
		if err := server.Shutdown(ctx); err != nil {
			_ = server.Close()
		}
	}
}

// A fixed set of zoom tiers bounds cache growth. Only registered grid
// posters can be resized, and Plex credentials never leave this process.
func (p *posterCache) rendition(id, width string) string {
	if width != "640" && width != "960" {
		return id
	}
	p.mu.RLock()
	source, ok := p.sources[id]
	p.mu.RUnlock()
	if !ok || source.Width != 320 || source.Height != 480 {
		return id
	}
	source.Width, _ = strconv.Atoi(width)
	source.Height = source.Width * 3 / 2
	return posterIDFromURL(p.register(source))
}

func (p *posterCache) serve(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/posters/")
	if len(id) != 64 || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	id = p.rendition(id, r.URL.Query().Get("w"))
	path, err := p.ensureCached(id)
	if err != nil {
		if err == errUnknownPoster {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "poster unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeFile(w, r, path)
}

var errUnknownPoster = fmt.Errorf("unknown poster id")

// ensureCached guarantees the poster for id is present on disk, fetching it
// from Plex at most once concurrently (singleflight dedupes overlapping serve
// and warm requests for the same poster). It returns the cached file path.
func (p *posterCache) ensureCached(id string) (string, error) {
	p.mu.RLock()
	source, ok := p.sources[id]
	p.mu.RUnlock()
	if !ok {
		return "", errUnknownPoster
	}
	path, err := p.cachedPath(id)
	if err != nil {
		return "", err
	}
	if p.recentFailure(id) {
		return "", fmt.Errorf("poster fetch failed recently")
	}
	if info, statErr := os.Stat(path); statErr == nil {
		if info.Size() > 0 {
			// Refresh the mtime on hits (throttled to hourly) so prune's
			// LRU order reflects access time, not write time — otherwise the
			// oldest-fetched posters are evicted even while in heavy use.
			if time.Since(info.ModTime()) > time.Hour {
				now := time.Now()
				_ = os.Chtimes(path, now, now)
			}
			return path, nil
		}
	} else if !os.IsNotExist(statErr) {
		return "", statErr
	}
	_, err, _ = p.group.Do(id, func() (any, error) {
		if info, statErr := os.Stat(path); statErr == nil && info.Size() > 0 {
			return nil, nil
		}
		if p.recentFailure(id) {
			return nil, fmt.Errorf("poster fetch failed recently")
		}
		if err := p.fetch(path, source); err != nil {
			// Back off only on definitive HTTP responses (e.g. a poster the
			// server rejects). Transport failures — a daemon that's briefly
			// unreachable — must retry on the next serve, not be hidden
			// for posterFailTTL.
			var httpErr posterHTTPError
			if errors.As(err, &httpErr) {
				p.recordFailure(id)
			}
			return nil, err
		}
		return nil, nil
	})
	if err != nil {
		return "", err
	}
	return path, nil
}

// posterFailTTL bounds how long a failed poster fetch suppresses retries.
// A cache hit clears nothing: the next attempt after the TTL re-tries Plex.
const posterFailTTL = 15 * time.Minute

func (p *posterCache) recentFailure(id string) bool {
	p.failMu.Lock()
	defer p.failMu.Unlock()
	at, ok := p.failures[id]
	return ok && time.Since(at) < posterFailTTL
}

func (p *posterCache) recordFailure(id string) {
	p.failMu.Lock()
	defer p.failMu.Unlock()
	if p.failures == nil {
		p.failures = make(map[string]time.Time)
	}
	// Bound the map: a broken Plex should not grow it without limit.
	if len(p.failures) > 1024 {
		p.failures = make(map[string]time.Time)
	}
	p.failures[id] = time.Now()
}

// warm pre-fetches the posters behind the given loopback URLs into the disk
// cache using a bounded worker pool. Call it (in a goroutine) when a screen of
// results is computed so images are already cached — a fast file serve — by the
// time the browser, capped at ~6 connections per origin, requests them.
func (p *posterCache) warm(urls []string) {
	var wg sync.WaitGroup
	for _, u := range urls {
		base, query, _ := strings.Cut(u, "?")
		id := posterIDFromURL(base)
		id = p.rendition(id, strings.TrimPrefix(query, "w="))
		if id == "" {
			continue
		}
		p.warmSem <- struct{}{}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			defer func() { <-p.warmSem }()
			_, _ = p.ensureCached(id)
		}(id)
	}
	wg.Wait()
}

// warmAll primes a small batch of preview posters. Switching categories
// supersedes pending work without blocking the visible window's own pool.
func (p *posterCache) warmAll(urls []string) {
	gen := p.warmAllGen.Add(1)
	var wg sync.WaitGroup
	for _, u := range urls {
		if p.warmAllGen.Load() != gen {
			break
		}
		id := posterIDFromURL(u)
		if id == "" {
			continue
		}
		p.warmAllSem <- struct{}{}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			defer func() { <-p.warmAllSem }()
			_, _ = p.ensureCached(id)
		}(id)
	}
	wg.Wait()
}

// posterIDFromURL extracts the 64-char cache id from a registered poster URL
// (either "/posters/<id>" or "http://host/posters/<id>").
func posterIDFromURL(u string) string {
	i := strings.LastIndex(u, "/posters/")
	if i < 0 {
		return ""
	}
	id := u[i+len("/posters/"):]
	if len(id) != 64 || strings.Contains(id, "/") {
		return ""
	}
	return id
}

func (p *posterCache) cachedPath(id string) (string, error) {
	dir, err := config.GetCacheDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "posters")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".img"), nil
}

// posterHTTPError marks a failure where the upstream actually answered (a
// non-200 status or a non-image body). Only these are subject to the failure
// backoff; transport errors are retried immediately.
type posterHTTPError struct{ msg string }

func (e posterHTTPError) Error() string { return e.msg }

// tmdbImageFile extracts the bare filename from a libserver "/local/tmdb/
// <size>/<file>" thumb path, reporting false for anything else (Plex metadata
// thumbs, external URLs, path tricks).
func tmdbImageFile(thumbPath string) (string, bool) {
	rest, ok := strings.CutPrefix(thumbPath, libserver.ImagePrefix)
	if !ok {
		return "", false
	}
	_, file, found := strings.Cut(rest, "/")
	if !found || file == "" || strings.Contains(file, "/") || strings.Contains(file, "..") {
		return "", false
	}
	switch strings.ToLower(filepath.Ext(file)) {
	case ".jpg", ".jpeg", ".png", ".webp":
		return file, true
	}
	return "", false
}

func (p *posterCache) candidateFetchURLs(source posterSource) ([]string, error) {
	if source.Raw {
		if strings.HasPrefix(source.ThumbPath, "http://") || strings.HasPrefix(source.ThumbPath, "https://") {
			// External/static URL (e.g. metadata-static.plex.tv): never send
			// our Plex token to a third-party host.
			return []string{source.ThumbPath}, nil
		}
		thumb := source.ThumbPath
		if !strings.HasPrefix(thumb, "/") {
			thumb = "/" + thumb
		}
		bases := []string{strings.TrimRight(source.ServerURL, "/")}
		if fb := strings.TrimRight(strings.TrimSpace(source.FallbackURL), "/"); fb != "" && !strings.EqualFold(fb, bases[0]) {
			bases = append(bases, fb)
		}
		urls := make([]string, 0, len(bases))
		for _, base := range bases {
			if base == "" {
				continue
			}
			endpoint, err := url.Parse(base + thumb)
			if err != nil {
				return nil, err
			}
			if source.Token != "" {
				q := endpoint.Query()
				q.Set("X-Plex-Token", source.Token)
				endpoint.RawQuery = q.Encode()
			}
			urls = append(urls, endpoint.String())
		}
		return urls, nil
	}
	if file, ok := tmdbImageFile(source.ThumbPath); ok {
		// Locally indexed items point at a libserver's /local/tmdb/ paths.
		// Fetch the same image straight from TMDB (the size the libserver
		// would have picked) instead of going through that server: when the
		// daemon is unreachable every uncached poster would otherwise hang
		// until the client timeout. No token is sent to TMDB.
		return []string{"https://image.tmdb.org/t/p/" + libserver.SizeFor(source.Width, source.Height) + "/" + file}, nil
	}
	bases := []string{strings.TrimRight(source.ServerURL, "/")}
	if fb := strings.TrimRight(strings.TrimSpace(source.FallbackURL), "/"); fb != "" && !strings.EqualFold(fb, bases[0]) {
		bases = append(bases, fb)
	}
	urls := make([]string, 0, len(bases))
	for _, base := range bases {
		if base == "" {
			continue
		}
		endpoint, err := url.Parse(base + "/photo/:/transcode")
		if err != nil {
			return nil, err
		}
		q := endpoint.Query()
		q.Set("width", strconv.Itoa(source.Width))
		q.Set("height", strconv.Itoa(source.Height))
		q.Set("minSize", "1")
		q.Set("upscale", "1")
		q.Set("url", source.ThumbPath)
		q.Set("X-Plex-Token", source.Token)
		endpoint.RawQuery = q.Encode()
		urls = append(urls, endpoint.String())
	}
	return urls, nil
}

func (p *posterCache) fetch(path string, source posterSource) error {
	targetURLs, err := p.candidateFetchURLs(source)
	if err != nil {
		return err
	}
	if len(targetURLs) == 0 {
		return fmt.Errorf("no poster URL available")
	}

	var resp *http.Response
	var lastErr error
	for i, targetURL := range targetURLs {
		req, reqErr := http.NewRequest(http.MethodGet, targetURL, nil)
		if reqErr != nil {
			return reqErr
		}
		// Bound primary attempt when a fallback URL exists so dead LAN IPs
		// fail over quickly instead of waiting the full 20s client timeout.
		if i == 0 && len(targetURLs) > 1 {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			req = req.WithContext(ctx)
			r, doErr := p.client.Do(req)
			if doErr != nil {
				cancel()
				lastErr = doErr
				continue
			}
			// Keep cancel paired with body close below via wrapper.
			resp = r
			defer cancel()
			break
		}
		r, doErr := p.client.Do(req)
		if doErr != nil {
			lastErr = doErr
			continue
		}
		resp = r
		break
	}
	if resp == nil {
		return lastErr
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return posterHTTPError{fmt.Sprintf("poster request returned %s", resp.Status)}
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "image/") {
		return posterHTTPError{"poster response is not an image"}
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".poster-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	written, copyErr := io.Copy(tmp, io.LimitReader(resp.Body, posterMaxImageBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written > posterMaxImageBytes {
		return fmt.Errorf("Plex poster exceeds size limit")
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	p.maybePrune()
	return nil
}

// maybePrune runs prune asynchronously at most once per posterPruneCooldown
// and never overlaps two concurrent directory walks.
func (p *posterCache) maybePrune() {
	now := time.Now().Unix()
	if last := p.lastPruned.Load(); last > 0 && time.Duration(now-last)*time.Second < posterPruneCooldown {
		return
	}
	if !p.pruning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer p.pruning.Store(false)
		p.lastPruned.Store(time.Now().Unix())
		p.prune()
	}()
}

func (p *posterCache) prune() {
	dir, err := config.GetCacheDir()
	if err != nil {
		return
	}
	dir = filepath.Join(dir, "posters")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type cachedFile struct {
		path string
		size int64
		mod  time.Time
	}
	files := make([]cachedFile, 0, len(entries))
	var total int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		total += info.Size()
		files = append(files, cachedFile{filepath.Join(dir, entry.Name()), info.Size(), info.ModTime()})
	}
	if total <= posterCacheMaxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, file := range files {
		if total <= posterCacheMaxBytes {
			break
		}
		if os.Remove(file.path) == nil {
			total -= file.size
		}
	}
}

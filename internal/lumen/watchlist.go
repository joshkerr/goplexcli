// Package lumen queries a companion Lumen (gowebdav) server to check whether
// it is running and fetch its synced movie watchlist.
package lumen

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultPort        = 8080
	defaultPositiveTTL = 30 * time.Second
	defaultNegativeTTL = 15 * time.Second
	maxWatchlistBytes  = 8 << 20
)

// WatchlistEntry is one movie on Lumen's watchlist.
type WatchlistEntry struct {
	Title  string `json:"title"`
	Year   string `json:"year"`
	TMDBID int    `json:"tmdbId,omitempty"`
	Date   string `json:"date,omitempty"`
}

// Options configures a Lumen watchlist client.
type Options struct {
	// URL is an explicit Lumen base URL (e.g. "http://127.0.0.1:8080").
	// When empty, the client auto-detects a local Lumen instance from
	// LocalConfigPath (default ~/.config/gowebdav/config.json) or port 8080.
	// Set to "off" to disable probing entirely.
	URL string
	// User and Pass are optional Basic Auth credentials for explicit URLs.
	User string
	Pass string
	// LocalConfigPath overrides ~/.config/gowebdav/config.json (for tests).
	LocalConfigPath string
	// HTTPClient overrides the default HTTP client (for tests).
	HTTPClient *http.Client
	// PositiveTTL and NegativeTTL control in-memory caching of Lumen responses.
	PositiveTTL time.Duration
	NegativeTTL time.Duration
}

// Client checks whether Lumen is running and retrieves its watchlist with
// bounded short-TTL caching so Home loads stay fast whether Lumen is up or down.
type Client struct {
	opts       Options
	httpClient *http.Client
	loopTLS    *http.Client

	mu        sync.Mutex
	cachedAt  time.Time
	available bool
	entries   []WatchlistEntry
}

// NewClient constructs a Lumen watchlist client.
func NewClient(opts Options) *Client {
	if opts.PositiveTTL <= 0 {
		opts.PositiveTTL = defaultPositiveTTL
	}
	if opts.NegativeTTL <= 0 {
		opts.NegativeTTL = defaultNegativeTTL
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DialContext: (&net.Dialer{
					Timeout: 2 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout: 2 * time.Second,
			},
		}
	}
	loopTLS := opts.HTTPClient
	if loopTLS == nil {
		loopTLS = &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DialContext: (&net.Dialer{
					Timeout: 2 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout: 2 * time.Second,
				TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, // loopback self-signed cert only
			},
		}
	}
	return &Client{
		opts:       opts,
		httpClient: hc,
		loopTLS:    loopTLS,
	}
}

type localConfig struct {
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	TLSCert  string `json:"tls_cert"`
	TLSKey   string `json:"tls_key"`
}

func defaultLocalConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "gowebdav", "config.json")
}

// resolveEndpoint determines the target Lumen base URL and credentials.
// Returned ok=false means Lumen probing is explicitly disabled.
func (c *Client) resolveEndpoint() (baseURL, user, pass string, isLoopback bool, ok bool) {
	raw := strings.TrimSpace(c.opts.URL)
	if strings.EqualFold(raw, "off") || strings.EqualFold(raw, "false") || strings.EqualFold(raw, "none") {
		return "", "", "", false, false
	}
	if raw != "" {
		u := strings.TrimRight(raw, "/")
		return u, c.opts.User, c.opts.Pass, isLoopbackURL(u), true
	}

	// Auto-detect a co-located Lumen instance from ~/.config/gowebdav/config.json.
	port := defaultPort
	scheme := "http"
	user = c.opts.User
	pass = c.opts.Pass

	cfgPath := c.opts.LocalConfigPath
	if cfgPath == "" {
		cfgPath = defaultLocalConfigPath()
	}
	if cfgPath != "" {
		if data, err := os.ReadFile(cfgPath); err == nil {
			var lc localConfig
			if json.Unmarshal(data, &lc) == nil {
				if lc.Port > 0 && lc.Port <= 65535 {
					port = lc.Port
				}
				if strings.TrimSpace(lc.TLSCert) != "" && strings.TrimSpace(lc.TLSKey) != "" {
					scheme = "https"
				}
				if user == "" && pass == "" {
					user = lc.Username
					pass = lc.Password
				}
			}
		}
	}

	return fmt.Sprintf("%s://127.0.0.1:%d", scheme, port), user, pass, true, true
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Watchlist returns Lumen's current watchlist if Lumen is reachable and running.
// When Lumen is not running, disabled, or unreachable, available is false.
func (c *Client) Watchlist(ctx context.Context) (entries []WatchlistEntry, available bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.cachedAt.IsZero() {
		ttl := c.opts.NegativeTTL
		if c.available {
			ttl = c.opts.PositiveTTL
		}
		if time.Since(c.cachedAt) < ttl {
			return cloneEntries(c.entries), c.available
		}
	}

	baseURL, user, pass, isLoopback, ok := c.resolveEndpoint()
	if !ok {
		c.cachedAt = time.Now()
		c.available = false
		c.entries = nil
		return nil, false
	}

	fetched, avail := c.fetch(ctx, baseURL, user, pass, isLoopback)
	c.cachedAt = time.Now()
	c.available = avail
	c.entries = fetched
	return cloneEntries(fetched), avail
}

func (c *Client) fetch(ctx context.Context, baseURL, user, pass string, isLoopback bool) ([]WatchlistEntry, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/web/api/watchlist", nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "application/json")
	if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}

	hc := c.httpClient
	if isLoopback && strings.HasPrefix(strings.ToLower(baseURL), "https://") {
		hc = c.loopTLS
	}

	resp, err := hc.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, false
	}

	var snap struct {
		Items []WatchlistEntry `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxWatchlistBytes)).Decode(&snap); err != nil {
		return nil, false
	}
	if snap.Items == nil {
		snap.Items = []WatchlistEntry{}
	}
	return snap.Items, true
}

func cloneEntries(in []WatchlistEntry) []WatchlistEntry {
	if len(in) == 0 {
		return nil
	}
	out := make([]WatchlistEntry, len(in))
	copy(out, in)
	return out
}

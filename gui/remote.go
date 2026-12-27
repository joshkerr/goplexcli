package main

// Remote download servers: the GUI-side client for `goplexcli serve` daemons
// running on other machines. Downloads sent to a remote server run there —
// with that machine's rclone, download directory, and sorting settings — and
// keep going after this GUI closes. Their progress is fetched by polling
// (ListRemoteDownloads, driven by a frontend interval) rather than events,
// and merged into the same Downloads panel with an origin badge.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/dlengine"
	"github.com/joshkerr/goplexcli/internal/dlserver"
)

// remoteIDSep joins a server name and its job ID into one globally unique ID
// ("media-server!dl_3_x.mkv"), so a single ID string routes cancel requests
// back to the right daemon. Server names are validated to never contain it.
const remoteIDSep = "!"

// remoteRequestTimeout bounds every call to a remote daemon. When a fallback
// URL is configured, the first attempt uses remoteFailoverTimeout (3s) so an
// unreachable LAN address fails over quickly while still leaving headroom for
// the fallback attempt.
const (
	remoteRequestTimeout     = 8 * time.Second
	remoteFailoverTimeout    = 3 * time.Second
	remoteHappyEyeballsDelay = 250 * time.Millisecond
)

// remoteClient is shared by all remote-daemon requests; per-request deadlines
// come from contexts so a stuck server can't wedge a poll cycle.
var remoteClient = &http.Client{}

// remoteActive remembers which base URL (primary or fallback) last responded
// for a server so poll cycles don't repeatedly stall on an unreachable LAN URL.
var (
	remoteActiveMu sync.Mutex
	remoteActive   = map[string]string{}
)

func resetRemoteActive() {
	remoteActiveMu.Lock()
	clear(remoteActive)
	remoteActiveMu.Unlock()
}

func remoteServerKey(rs config.RemoteServer) string {
	return strings.TrimRight(strings.TrimSpace(rs.URL), "/") + "\x00" + strings.TrimRight(strings.TrimSpace(rs.FallbackURL), "/")
}

func remoteCandidates(rs config.RemoteServer) []string {
	primary := strings.TrimRight(strings.TrimSpace(rs.URL), "/")
	fallback := strings.TrimRight(strings.TrimSpace(rs.FallbackURL), "/")
	if fallback == "" || fallback == primary {
		return []string{primary}
	}
	remoteActiveMu.Lock()
	active := remoteActive[remoteServerKey(rs)]
	remoteActiveMu.Unlock()
	if active == fallback {
		return []string{fallback, primary}
	}
	return []string{primary, fallback}
}

func setRemoteActive(rs config.RemoteServer, baseURL string) {
	if strings.TrimSpace(rs.FallbackURL) == "" {
		return
	}
	remoteActiveMu.Lock()
	remoteActive[remoteServerKey(rs)] = baseURL
	remoteActiveMu.Unlock()
}

// RemoteServerDTO is a registered remote download server, as edited in the
// Settings view.
type RemoteServerDTO struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	FallbackURL string `json:"fallbackUrl,omitempty"`
	Token       string `json:"token"`
	Enabled     bool   `json:"enabled"`
}

// RemoteTestDTO is the result of probing a remote server from the Settings
// view, so misconfiguration (wrong URL vs. wrong token) is diagnosed before
// any download is sent.
type RemoteTestDTO struct {
	Online   bool   `json:"online"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Platform string `json:"platform"`
	Note     string `json:"note,omitempty"`
	Error    string `json:"error,omitempty"`
}

// ---- Bound methods: server registry ----

// ListRemoteServers returns the registered remote download servers.
func (a *App) ListRemoteServers() []RemoteServerDTO {
	cfg := a.config()
	out := make([]RemoteServerDTO, 0, len(cfg.RemoteServers))
	for _, r := range cfg.RemoteServers {
		out = append(out, RemoteServerDTO{
			Name:        r.Name,
			URL:         r.URL,
			FallbackURL: r.FallbackURL,
			Token:       r.Token,
			Enabled:     r.Enabled,
		})
	}
	return out
}

// SaveRemoteServers replaces the registered remote download servers. Names are
// cleaned of the ID separator, default to the URL's host when blank, and are
// de-duplicated so each server can be addressed unambiguously.
func (a *App) SaveRemoteServers(servers []RemoteServerDTO) error {
	cfg := a.config()
	seen := map[string]bool{}
	list := make([]config.RemoteServer, 0, len(servers))
	for _, s := range servers {
		r := config.RemoteServer{
			Name:        strings.ReplaceAll(strings.TrimSpace(s.Name), remoteIDSep, ""),
			URL:         strings.TrimSpace(s.URL),
			FallbackURL: strings.TrimSpace(s.FallbackURL),
			Token:       strings.TrimSpace(s.Token),
			Enabled:     s.Enabled,
		}
		if r.Name == "" {
			r.Name = hostOfURL(r.URL)
		}
		base := r.Name
		for n := 2; seen[r.Name]; n++ {
			r.Name = fmt.Sprintf("%s-%d", base, n)
		}
		seen[r.Name] = true
		if err := r.Validate(); err != nil {
			return fmt.Errorf("server %q: %w", r.Name, err)
		}
		list = append(list, r)
	}
	cfg.RemoteServers = list
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}
	resetRemoteActive()
	a.reloadConfig()
	return nil
}

// hostOfURL extracts a display name from a URL ("http://nas:47821" → "nas").
func hostOfURL(rawURL string) string {
	rest, ok := strings.CutPrefix(rawURL, "http://")
	if !ok {
		rest, _ = strings.CutPrefix(rawURL, "https://")
	}
	if i := strings.IndexAny(rest, ":/"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" {
		return "server"
	}
	return rest
}

func probeSingleRemoteURL(url, token string) RemoteTestDTO {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var ping dlserver.PingResponse
	if err := remoteGet(ctx, url, "/api/v1/ping", "", &ping); err != nil {
		return RemoteTestDTO{Error: err.Error()}
	}
	out := RemoteTestDTO{Online: true, Name: ping.Name, Version: ping.Version, Platform: ping.Platform}
	var jobs []dlengine.Progress
	if err := remoteGet(ctx, url, "/api/v1/downloads", token, &jobs); err != nil {
		out.Error = err.Error()
	}
	return out
}

// TestRemoteServer probes a daemon's primary URL (and optional fallback URL
// concurrently): ping (no auth) to check reachability, then an authenticated
// list to check the token. A reachable daemon with a bad token reports the
// auth error rather than "offline" — more actionable.
func (a *App) TestRemoteServer(url, fallbackURL, token string) RemoteTestDTO {
	url = strings.TrimSpace(url)
	fallbackURL = strings.TrimSpace(fallbackURL)
	token = strings.TrimSpace(token)
	if fallbackURL == "" {
		return probeSingleRemoteURL(url, token)
	}

	var primary, fallback RemoteTestDTO
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		primary = probeSingleRemoteURL(url, token)
	}()
	go func() {
		defer wg.Done()
		fallback = probeSingleRemoteURL(fallbackURL, token)
	}()
	wg.Wait()

	primaryOK := primary.Online && primary.Error == ""
	fallbackOK := fallback.Online && fallback.Error == ""
	switch {
	case primaryOK && fallbackOK:
		primary.Note = "primary + fallback"
		return primary
	case primaryOK:
		primary.Note = "primary ok; fallback unreachable"
		return primary
	case fallbackOK:
		fallback.Note = "via fallback"
		return fallback
	case primary.Online:
		return primary
	case fallback.Online:
		return fallback
	default:
		return primary
	}
}

// ---- Bound methods: sending downloads ----

// DownloadRemote sends the given cached items (by Plex key) to a registered
// remote server, which downloads them on its own machine. The call returns as
// soon as the server accepts the batch; progress arrives via polling.
//
// onExisting matches Download's policy for files already present on the
// server: "skip" drops those transfers, "replace" deletes first, "" overwrites.
func (a *App) DownloadRemote(keys []string, serverName string, onExisting string) error {
	if len(keys) == 0 {
		return fmt.Errorf("no items to download")
	}
	rs, err := a.remoteServerByName(serverName)
	if err != nil {
		return err
	}
	c := a.media()
	if c == nil {
		return fmt.Errorf("media cache is empty")
	}
	items, missing, err := a.resolveItems(c, keys)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("%d of %d items not found in cache", len(missing), len(keys))
	}

	var reqs []dlserver.DownloadRequest
	for _, it := range items {
		if it.RclonePath == "" {
			continue // no rclone path; skip silently, matching Download
		}
		// Episodes carry the show title: that's the name rclonecp's poster
		// search needs, and it routes the file into TV Shows/<show>/.
		title := it.Title
		if it.Type == "episode" && it.ParentTitle != "" {
			title = it.ParentTitle
		}
		reqs = append(reqs, dlserver.DownloadRequest{
			Src:        it.RclonePath,
			Type:       it.Type,
			Show:       it.ParentTitle,
			Title:      title,
			Year:       it.Year,
			OnExisting: onExisting,
		})
	}
	if len(reqs) == 0 {
		return fmt.Errorf("none of the selected items have a downloadable path")
	}

	ctx, cancel := context.WithTimeout(context.Background(), remoteRequestTimeout)
	defer cancel()
	var res dlserver.SubmitResult
	if err := remotePostServer(ctx, rs, "/api/v1/downloads", reqs, &res); err != nil {
		return fmt.Errorf("failed to send to %s: %w", rs.Name, err)
	}
	return nil
}

func (a *App) remoteServerByName(name string) (config.RemoteServer, error) {
	for _, r := range a.config().GetEnabledRemoteServers() {
		if r.Name == name {
			return r, nil
		}
	}
	return config.RemoteServer{}, fmt.Errorf("unknown remote server %q", name)
}

// ---- Bound methods: tracking remote jobs ----

// ListRemoteDownloads fetches the job lists of every enabled remote server
// concurrently and merges them, newest first. Job IDs are namespaced with the
// server name and Origin is set so the Downloads panel can badge them.
// Unreachable servers simply contribute nothing — the poll cycle must degrade
// silently when a machine is off.
func (a *App) ListRemoteDownloads() []DownloadProgress {
	servers := a.config().GetEnabledRemoteServers()
	if len(servers) == 0 {
		return []DownloadProgress{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), remoteRequestTimeout)
	defer cancel()

	var mu sync.Mutex
	var out []DownloadProgress
	var wg sync.WaitGroup
	for _, rs := range servers {
		wg.Add(1)
		go func(rs config.RemoteServer) {
			defer wg.Done()
			var jobs []dlengine.Progress
			if err := remoteGetServer(ctx, rs, "/api/v1/downloads", &jobs); err != nil {
				return
			}
			for i := range jobs {
				jobs[i].ID = rs.Name + remoteIDSep + jobs[i].ID
				jobs[i].Origin = rs.Name
			}
			mu.Lock()
			out = append(out, jobs...)
			mu.Unlock()
		}(rs)
	}
	wg.Wait()

	sort.Slice(out, func(i, j int) bool {
		if out[i].QueuedAt != out[j].QueuedAt {
			return out[i].QueuedAt > out[j].QueuedAt
		}
		return out[i].Seq > out[j].Seq
	})
	if out == nil {
		out = []DownloadProgress{}
	}
	return out
}

// CancelRemoteDownload aborts a job on whichever server its namespaced ID
// names.
func (a *App) CancelRemoteDownload(id string) error {
	serverName, jobID, ok := strings.Cut(id, remoteIDSep)
	if !ok {
		return fmt.Errorf("malformed remote download id %q", id)
	}
	rs, err := a.remoteServerByName(serverName)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteRequestTimeout)
	defer cancel()
	return remotePostServer(ctx, rs, "/api/v1/downloads/"+jobID+"/cancel", nil, nil)
}

// ClearRemoteDownloadHistory removes finished entries on every enabled remote
// server. Unreachable servers are skipped; their history clears next time.
func (a *App) ClearRemoteDownloadHistory() error {
	ctx, cancel := context.WithTimeout(context.Background(), remoteRequestTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, rs := range a.config().GetEnabledRemoteServers() {
		wg.Add(1)
		go func(rs config.RemoteServer) {
			defer wg.Done()
			_ = remotePostServer(ctx, rs, "/api/v1/downloads/clear-finished", nil, nil)
		}(rs)
	}
	wg.Wait()
	return nil
}

// ---- HTTP helpers ----

// remoteHTTPError represents an HTTP >= 400 response returned by a reachable
// daemon; failover never retries these (e.g. bad token or validation error).
type remoteHTTPError struct {
	msg string
}

func (e remoteHTTPError) Error() string { return e.msg }

func remoteGetServer(ctx context.Context, rs config.RemoteServer, path string, into any) error {
	return remoteCallServer(ctx, rs, http.MethodGet, path, nil, into)
}

func remotePostServer(ctx context.Context, rs config.RemoteServer, path string, body, into any) error {
	return remoteCallServer(ctx, rs, http.MethodPost, path, body, into)
}

func remoteCallServer(ctx context.Context, rs config.RemoteServer, method, path string, body, into any) error {
	var payload []byte
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = data
	}

	candidates := remoteCandidates(rs)
	// Idempotent GETs with a fallback race via Happy Eyeballs (250ms primary
	// head-start) so a blackholed LAN IP fails over in ~250ms instead of 3s.
	if method == http.MethodGet && len(candidates) > 1 {
		return remoteGetHappyEyeballs(ctx, rs, candidates, path, into)
	}

	var lastErr error
	for i, baseURL := range candidates {
		attemptCtx := ctx
		var cancel context.CancelFunc
		if i == 0 && len(candidates) > 1 {
			attemptCtx, cancel = context.WithTimeout(ctx, remoteFailoverTimeout)
		}

		var rdr io.Reader
		if payload != nil {
			rdr = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(attemptCtx, method, baseURL+path, rdr)
		if err != nil {
			if cancel != nil {
				cancel()
			}
			return err
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		err = remoteDo(req, rs.Token, into)
		if cancel != nil {
			cancel()
		}
		if err == nil {
			setRemoteActive(rs, baseURL)
			return nil
		}
		var httpErr remoteHTTPError
		if ok := isRemoteHTTPError(err, &httpErr); ok {
			setRemoteActive(rs, baseURL)
			return err
		}
		if ctx.Err() != nil {
			return err
		}
		lastErr = err
	}
	return lastErr
}

// remoteGetHappyEyeballs races primary and fallback GET endpoints with a
// 250ms primary head-start. If primary fails immediately with a transport
// error, fallback launches immediately without waiting out the head-start.
func remoteGetHappyEyeballs(ctx context.Context, rs config.RemoteServer, candidates []string, path string, into any) error {
	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()

	type outcome struct {
		baseURL string
		body    []byte
		err     error
		isHTTP  bool
	}
	results := make(chan outcome, len(candidates))
	primaryFailed := make(chan struct{})

	runAttempt := func(baseURL string) {
		req, err := http.NewRequestWithContext(raceCtx, http.MethodGet, baseURL+path, nil)
		if err != nil {
			results <- outcome{baseURL: baseURL, err: err}
			return
		}
		data, err := remoteDoBytes(req, rs.Token)
		var httpErr remoteHTTPError
		isHTTP := isRemoteHTTPError(err, &httpErr)
		results <- outcome{baseURL: baseURL, body: data, err: err, isHTTP: isHTTP}
	}

	go func() {
		req, err := http.NewRequestWithContext(raceCtx, http.MethodGet, candidates[0]+path, nil)
		if err != nil {
			close(primaryFailed)
			results <- outcome{baseURL: candidates[0], err: err}
			return
		}
		data, err := remoteDoBytes(req, rs.Token)
		var httpErr remoteHTTPError
		isHTTP := isRemoteHTTPError(err, &httpErr)
		if err != nil && !isHTTP {
			close(primaryFailed)
		}
		results <- outcome{baseURL: candidates[0], body: data, err: err, isHTTP: isHTTP}
	}()

	go func() {
		timer := time.NewTimer(remoteHappyEyeballsDelay)
		defer timer.Stop()
		select {
		case <-raceCtx.Done():
			results <- outcome{baseURL: candidates[1], err: raceCtx.Err()}
			return
		case <-primaryFailed:
		case <-timer.C:
		}
		if raceCtx.Err() != nil {
			results <- outcome{baseURL: candidates[1], err: raceCtx.Err()}
			return
		}
		runAttempt(candidates[1])
	}()

	var lastErr error
	for range candidates {
		res := <-results
		if res.err == nil {
			cancelRace()
			setRemoteActive(rs, res.baseURL)
			if into == nil {
				return nil
			}
			return json.Unmarshal(res.body, into)
		}
		if res.isHTTP {
			cancelRace()
			setRemoteActive(rs, res.baseURL)
			return res.err
		}
		lastErr = res.err
	}
	return lastErr
}

func remoteDoBytes(req *http.Request, token string) ([]byte, error) {
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := remoteClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e) == nil && e.Error != "" {
			return nil, remoteHTTPError{msg: e.Error}
		}
		return nil, remoteHTTPError{msg: fmt.Sprintf("server returned %s", resp.Status)}
	}
	return io.ReadAll(resp.Body)
}

func isRemoteHTTPError(err error, target *remoteHTTPError) bool {
	if e, ok := err.(remoteHTTPError); ok {
		*target = e
		return true
	}
	return false
}

func remoteGet(ctx context.Context, baseURL, path, token string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+path, nil)
	if err != nil {
		return err
	}
	return remoteDo(req, token, into)
}

func remotePost(ctx context.Context, baseURL, path, token string, body, into any) error {
	var rdr io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return remoteDo(req, token, into)
}

func remoteDo(req *http.Request, token string, into any) error {
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := remoteClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		// The daemon's errors are {"error": "..."} — surface the message.
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e) == nil && e.Error != "" {
			return remoteHTTPError{msg: e.Error}
		}
		return remoteHTTPError{msg: fmt.Sprintf("server returned %s", resp.Status)}
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

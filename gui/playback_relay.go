package main

import (
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"time"
)

// relayPlayback replaces this play's URLs in place. Only the exact files
// resolved by GetStream are accessible, and only until mpv exits.
func relayPlayback(streams []string, subtitles [][]string) (func(), error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	base := "http://" + listener.Addr().String()
	targets := make(map[string]string)
	register := func(files []string) {
		for i, raw := range files {
			// Locally selected SRTs are already readable by mpv.
			if filepath.IsAbs(raw) {
				continue
			}
			key := "/" + rand.Text()
			// Keep the filename so mpv can recognize sidecar languages.
			if u, err := url.Parse(raw); err == nil {
				key += "/" + path.Base(u.Path)
			}
			targets[key] = raw
			files[i] = base + (&url.URL{Path: key}).EscapedPath()
		}
	}
	register(streams)
	for _, subs := range subtitles {
		register(subs)
	}

	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			target, ok := targets[r.URL.Path]
			if !ok || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
				http.NotFound(w, r)
				return
			}
			servePlaybackFile(w, r, target)
		}),
	}
	go func() { _ = server.Serve(listener) }()
	return func() { _ = server.Close() }, nil
}

// Forward seeks and cancellation without buffering a movie or forwarding
// arbitrary client headers, redirects or token-bearing upstream errors.
func servePlaybackFile(w http.ResponseWriter, r *http.Request, target string) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, nil)
	if err != nil {
		http.Error(w, "invalid stream URL", http.StatusBadGateway)
		return
	}
	for _, key := range []string{"Range", "If-Range"} {
		if v := r.Header.Get(key); v != "" {
			req.Header.Set(key, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, "stream unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, key := range []string{"Accept-Ranges", "Content-Range", "Content-Type", "Content-Length", "Content-Disposition", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(key); v != "" {
			w.Header().Set(key, v)
		}
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		w.Header().Del("Content-Length")
		w.WriteHeader(resp.StatusCode)
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

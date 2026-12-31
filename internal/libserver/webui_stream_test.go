package libserver

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrismWebUIAndCSP(t *testing.T) {
	fx := newFixture(t, Options{})

	for _, tc := range []struct {
		path   string
		ct     string
		needle string
	}{
		{"/", "text/html", "<title>Prism"},
		{"/", "text/html", "Powered by <strong class=\"footer-brand-name\">Prism</strong>"},
		{"/player", "text/html", "player-video"},
		{"/favicon.svg", "image/svg+xml", "<svg"},
		{"/web/static/app.css", "text/css", "--gold-500"},
		{"/web/static/common.js", "application/javascript", "window.Prism"},
		{"/web/static/library.js", "application/javascript", "/api/v1/browse"},
		{"/web/static/player.js", "application/javascript", "/api/v1/stream/info"},
	} {
		resp, body := get(t, fx.srv.URL+tc.path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d", tc.path, resp.StatusCode)
		}
		if gotCT := resp.Header.Get("Content-Type"); !strings.Contains(gotCT, tc.ct) {
			t.Fatalf("GET %s: content-type %q, want %q", tc.path, gotCT, tc.ct)
		}
		if !strings.Contains(string(body), tc.needle) {
			t.Fatalf("GET %s: missing %q", tc.path, tc.needle)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
			t.Fatalf("GET %s: unexpected CSP %q", tc.path, csp)
		}
	}

	// Path traversal under /web/static/ is rejected.
	resp, _ := get(t, fx.srv.URL+"/web/static/..%2Fserver.go")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("traversal status = %d", resp.StatusCode)
	}
}

func signTestCFJWT(t *testing.T, priv *rsa.PrivateKey, kid, iss, aud string, exp time.Time) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": kid, "typ": "JWT"})
	payJSON, _ := json.Marshal(map[string]any{
		"iss": iss,
		"aud": []string{aud},
		"exp": exp.Unix(),
		"nbf": time.Now().Add(-1 * time.Minute).Unix(),
	})
	unsigned := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCloudflareAccessFailClosedAndLANCompat(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "test-kid-1"
	const team = "kerr.cloudflareaccess.com"
	const aud = "prism-aud-12345"

	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		eBytes := big.NewInt(int64(priv.PublicKey.E)).Bytes()
		_ = json.NewEncoder(w).Encode(cfJWKSet{
			Keys: []cfJWK{{
				Kty: "RSA",
				Kid: kid,
				N:   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
				E:   base64.RawURLEncoding.EncodeToString(eBytes),
			}},
		})
	}))
	defer jwksSrv.Close()

	origURL := certsURLForTeam
	certsURLForTeam = func(string) string { return jwksSrv.URL }
	t.Cleanup(func() {
		certsURLForTeam = origURL
		cfAccessMu.Lock()
		cfAccessCerts = map[string]cfCertCacheEntry{}
		cfAccessVerified = map[string]time.Time{}
		cfAccessMu.Unlock()
	})

	// Configure CF Access with empty primary Token (matches thevault's LAN setup)
	// plus a FallbackToken (daemon serve_token).
	fx := newFixture(t, Options{
		FallbackToken:      "vault-serve-token",
		CFAccessTeamDomain: team,
		CFAccessAUD:        aud,
	})

	// 1. Direct unproxied IP request (LAN client) continues working without a token.
	resp, _ := get(t, fx.srv.URL+"/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("direct unproxied LAN request failed: %d", resp.StatusCode)
	}

	// 2. Proxied Cloudflare Tunnel request without JWT fails closed (401).
	resp, _ = get(t, fx.srv.URL+"/", "Cf-Ray", "89abc-DFW")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated proxied request status = %d, want 401", resp.StatusCode)
	}

	// 3. Wrong AUD JWT fails closed (401).
	badTok := signTestCFJWT(t, priv, kid, "https://"+team, "wrong-aud", time.Now().Add(10*time.Minute))
	resp, _ = get(t, fx.srv.URL+"/", "Cf-Ray", "89abc-DFW", "Cf-Access-Jwt-Assertion", badTok)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong-AUD JWT status = %d, want 401", resp.StatusCode)
	}

	// 4. Valid RS256 Cloudflare Access JWT succeeds (header or CF_Authorization cookie).
	goodTok := signTestCFJWT(t, priv, kid, "https://"+team, aud, time.Now().Add(10*time.Minute))
	resp, _ = get(t, fx.srv.URL+"/", "Cf-Ray", "89abc-DFW", "Cf-Access-Jwt-Assertion", goodTok)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid JWT header status = %d, want 200", resp.StatusCode)
	}
	resp, _ = get(t, fx.srv.URL+"/", "Cf-Ray", "89abc-DFW", "Cookie", "CF_Authorization="+goodTok)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid JWT cookie status = %d, want 200", resp.StatusCode)
	}

	// 5. Cross-site POST with cookie is blocked by CSRF check.
	postReq, _ := http.NewRequest(http.MethodPost, fx.srv.URL+"/:/timeline?ratingKey="+fx.id+"&state=paused&time=1000&duration=5000", nil)
	postReq.Header.Set("Cf-Ray", "89abc-DFW")
	postReq.Header.Set("Cookie", "CF_Authorization="+goodTok)
	postReq.Header.Set("Sec-Fetch-Site", "cross-site")
	postResp, err := http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cross-site POST status = %d, want 401", postResp.StatusCode)
	}

	// 6. FallbackToken (X-Plex-Token or Bearer) works over proxied connection too.
	resp, _ = get(t, fx.srv.URL+ItemKey(fx.id), "Cf-Ray", "89abc-DFW", "Authorization", "Bearer vault-serve-token")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("FallbackToken Bearer status = %d, want 200", resp.StatusCode)
	}
}

func TestMKVLiveRemuxHLSAndSubtitles(t *testing.T) {
	if !hasFFmpegTools() {
		t.Skip("ffmpeg/ffprobe not installed")
	}

	dir := t.TempDir()
	srtPath := filepath.Join(dir, "input.srt")
	if err := os.WriteFile(srtPath, []byte("1\n00:00:00,100 --> 00:00:01,500\nHello from Prism!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mkvPath := filepath.Join(dir, "Sample.2026.mkv")
	gen := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=320x180:rate=24:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2",
		"-i", srtPath,
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "24",
		"-c:a", "ac3", "-b:a", "192k",
		"-c:s", "srt", "-metadata:s:s:0", "language=eng",
		mkvPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg test clip generation unavailable: %v (%s)", err, out)
	}
	st, err := os.Stat(mkvPath)
	if err != nil {
		t.Fatal(err)
	}

	const itemID = "mkvitem01"
	res := &fakeResolver{items: map[string]FileInfo{
		itemID: {Path: mkvPath, Size: st.Size(), Duration: 2000, Title: "Sample 2026", Type: "movie"},
	}}
	s := New(res, Options{Token: "tok123", ImageCacheDir: filepath.Join(dir, "imgs")})
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	// 1. /api/v1/stream/info requires auth and mints an item-scoped ticket.
	resp, _ := get(t, srv.URL+"/api/v1/stream/info?id="+itemID)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth stream/info = %d", resp.StatusCode)
	}
	resp, body := get(t, srv.URL+"/api/v1/stream/info?id="+itemID, "X-Plex-Token", "tok123")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream/info = %d: %s", resp.StatusCode, body)
	}
	var info StreamInfoResponse
	if err := json.Unmarshal(body, &info); err != nil {
		t.Fatal(err)
	}
	if !info.CanStream || info.Ticket == "" || info.ServerBufferMB != 64 || info.BitrateBps <= 0 || info.Video == nil || info.Video.Codec != "h264" || len(info.AudioTracks) != 1 || len(info.Subtitles) != 1 {
		t.Fatalf("unexpected StreamInfoResponse: %+v", info)
	}

	// 2. Ticket authorizes live fMP4 remux without X-Plex-Token header + live /stream/stats!
	const pipeSid = "prismpipe12345"
	resp, fmp4 := get(t, srv.URL+"/api/v1/stream?id="+itemID+"&sid="+pipeSid+"&ticket="+info.Ticket+"&mode=remux")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fMP4 stream = %d: %s", resp.StatusCode, fmp4)
	}
	if !bytes.Contains(fmp4, []byte("ftyp")) || !bytes.Contains(fmp4, []byte("moov")) || !bytes.Contains(fmp4, []byte("moof")) {
		t.Fatalf("expected fragmented MP4 boxes, got %d bytes", len(fmp4))
	}
	resp, statsRaw := get(t, srv.URL+"/api/v1/stream/stats?sid="+pipeSid+"&id="+itemID+"&ticket="+info.Ticket)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream/stats = %d: %s", resp.StatusCode, statsRaw)
	}
	var stOut StreamStatsResponse
	if err := json.Unmarshal(statsRaw, &stOut); err != nil {
		t.Fatal(err)
	}
	if stOut.SessionID != pipeSid || stOut.Kind != "pipe" || stOut.MuxedBytes <= 0 || stOut.SentBytes != int64(len(fmp4)) || !stOut.EOF {
		t.Fatalf("unexpected pipe StreamStatsResponse: %+v (len=%d)", stOut, len(fmp4))
	}

	// 3. Embedded subtitle track extracts to WebVTT via ticket.
	subStreamIdx := info.Subtitles[0].StreamIndex
	resp, vtt := get(t, srv.URL+"/api/v1/stream/subs?id="+itemID+"&ticket="+info.Ticket+"&s="+itoaTest(subStreamIdx))
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(vtt), "WEBVTT") || !strings.Contains(string(vtt), "Hello from Prism!") {
		t.Fatalf("embedded WebVTT = %d: %s", resp.StatusCode, vtt)
	}

	// 4. Safari HLS session produces playlist + init.mp4 + fMP4 segments.
	hlsReqBody, _ := json.Marshal(map[string]any{
		"id":     itemID,
		"ticket": info.Ticket,
		"mode":   "remux",
		"start":  0,
	})
	hlsResp, err := http.Post(srv.URL+"/api/v1/stream/hls", "application/json", bytes.NewReader(hlsReqBody))
	if err != nil {
		t.Fatal(err)
	}
	defer hlsResp.Body.Close()
	if hlsResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/stream/hls = %d", hlsResp.StatusCode)
	}
	var hlsOut hlsStartResponse
	if err := json.NewDecoder(hlsResp.Body).Decode(&hlsOut); err != nil {
		t.Fatal(err)
	}
	resp, m3u8 := get(t, srv.URL+hlsOut.PlaylistURL)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(m3u8), "init.mp4?ticket=") || !strings.Contains(string(m3u8), ".m4s?ticket=") {
		t.Fatalf("HLS playlist = %d: %s", resp.StatusCode, m3u8)
	}
	delReq, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/stream/hls?sid="+hlsOut.SessionID+"&ticket="+info.Ticket, nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

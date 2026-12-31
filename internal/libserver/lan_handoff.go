package libserver

// Automatic LAN detection and signed handoff from Cloudflare Tunnel back to
// direct LAN HTTP for Beacon / Prism.
//
// When a browser opens https://beacon.joshkerr.com while on the same home
// network as this server, Cloudflare sends the client's public WAN IP in
// Cf-Connecting-Ip. The server periodically caches its own public WAN IP (via
// Cloudflare's trace endpoint) in the background; when both match and the
// request is already authorized, Beacon redirects the browser straight to
// http://<lan-ip>:47822/web/lan-handoff with a single-use HMAC-signed token.
// The LAN endpoint verifies the private/loopback socket and consumes the token,
// sets an HttpOnly LAN-only session cookie, and redirects to the requested page.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	lanHandoffTokenTTL    = 90 * time.Second
	lanSessionCookieName  = "prism_lan_session"
	lanSessionTTL         = 12 * time.Hour
	lanOptOutCookieName   = "prism_nolan"
	publicIPCacheTTL      = 10 * time.Minute
	publicIPRetryTTL      = 1 * time.Minute
	lanHandoffMaxNonces   = 256
	publicIPTraceEndpoint = "https://1.1.1.1/cdn-cgi/trace"
)

var (
	lanSecretOnce sync.Once
	lanSecret     [32]byte

	lanNoncesMu sync.Mutex
	lanNonces   = map[string]time.Time{}

	publicIPMu       sync.Mutex
	publicIPCached   netip.Addr
	publicIPChecked  time.Time
	publicIPInFlight bool

	// fetchPublicIPFunc is overridden in tests so unit tests never touch the network.
	fetchPublicIPFunc = fetchServerPublicIP
)

func getLANSecret() []byte {
	lanSecretOnce.Do(func() {
		if _, err := rand.Read(lanSecret[:]); err != nil {
			copy(lanSecret[:], []byte("prism-fallback-lan-handoff-key!!"))
		}
	})
	return lanSecret[:]
}

func fetchServerPublicIP(ctx context.Context) (netip.Addr, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, publicIPTraceEndpoint, nil)
	if err != nil {
		return netip.Addr{}, err
	}
	client := &http.Client{Timeout: 2500 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return netip.Addr{}, io.ErrUnexpectedEOF
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return netip.Addr{}, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "ip=") {
			addr, perr := netip.ParseAddr(strings.TrimSpace(strings.TrimPrefix(line, "ip=")))
			if perr == nil {
				return addr.Unmap(), nil
			}
		}
	}
	return netip.Addr{}, io.ErrUnexpectedEOF
}

// warmServerPublicIP refreshes the cached WAN IP asynchronously. No-op under
// `go test` so unit tests never make outbound network calls.
func warmServerPublicIP() {
	if testing.Testing() {
		return
	}
	_ = getCachedServerPublicIP()
}

func getCachedServerPublicIP() netip.Addr {
	publicIPMu.Lock()
	cached := publicIPCached
	checked := publicIPChecked
	inFlight := publicIPInFlight
	ttl := publicIPCacheTTL
	if !cached.IsValid() {
		ttl = publicIPRetryTTL
	}
	needRefresh := !inFlight && (checked.IsZero() || time.Since(checked) >= ttl)
	if needRefresh {
		publicIPInFlight = true
	}
	fn := fetchPublicIPFunc
	publicIPMu.Unlock()

	if needRefresh && fn != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			addr, err := fn(ctx)
			publicIPMu.Lock()
			publicIPChecked = time.Now()
			if err == nil && addr.IsValid() {
				publicIPCached = addr.Unmap()
			}
			publicIPInFlight = false
			publicIPMu.Unlock()
		}()
	}
	return cached
}

func clientWANIP(r *http.Request) (netip.Addr, bool) {
	if raw := strings.TrimSpace(r.Header.Get("Cf-Connecting-Ip")); raw != "" {
		if addr, err := netip.ParseAddr(raw); err == nil {
			return addr.Unmap(), true
		}
	}
	if r.Header.Get("Cf-Ray") != "" {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if addr, err := netip.ParseAddr(strings.TrimSpace(first)); err == nil {
				return addr.Unmap(), true
			}
		}
	}
	return netip.Addr{}, false
}

func sameHomeLAN(clientIP, serverIP netip.Addr) bool {
	if !clientIP.IsValid() || !serverIP.IsValid() {
		return false
	}
	clientIP = clientIP.Unmap()
	serverIP = serverIP.Unmap()
	if !clientIP.IsGlobalUnicast() || clientIP.IsPrivate() || !serverIP.IsGlobalUnicast() || serverIP.IsPrivate() {
		return false
	}
	if clientIP.Is4() && serverIP.Is4() {
		return clientIP == serverIP
	}
	if clientIP.Is6() && serverIP.Is6() {
		return netip.PrefixFrom(clientIP, 64).Masked() == netip.PrefixFrom(serverIP, 64).Masked()
	}
	return false
}

func clientOnSameLAN(r *http.Request) bool {
	if !isProxiedRequest(r) {
		return false
	}
	cIP, ok := clientWANIP(r)
	if !ok {
		return false
	}
	sIP := getCachedServerPublicIP()
	return sameHomeLAN(cIP, sIP)
}

func isPrivateOrLoopbackRemote(r *http.Request) bool {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "" {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast()
}

func sanitizePrismLANNextPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	if strings.ContainsAny(raw, "\r\n\\") {
		return "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	switch u.Path {
	case "/", "/web", "/web/", "/player", "/web/player":
	default:
		return "/"
	}
	q := u.Query()
	q.Del("lan")
	q.Del("nolan")
	u.RawQuery = q.Encode()
	return u.RequestURI()
}

func signLANPayload(payload string) string {
	mac := hmac.New(sha256.New, getLANSecret())
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func verifyLANSignature(payload, sigB64 string) bool {
	got, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, getLANSecret())
	mac.Write([]byte(payload))
	return hmac.Equal(got, mac.Sum(nil))
}

func mintLANHandoffToken(nextPath string) string {
	nextPath = sanitizePrismLANNextPath(nextPath)
	exp := time.Now().Add(lanHandoffTokenTTL)
	expStr := strconv.FormatInt(exp.Unix(), 10)
	var nb [12]byte
	_, _ = rand.Read(nb[:])
	nonce := hex.EncodeToString(nb[:])

	lanNoncesMu.Lock()
	now := time.Now()
	for k, until := range lanNonces {
		if now.After(until) {
			delete(lanNonces, k)
		}
	}
	if len(lanNonces) >= lanHandoffMaxNonces {
		for k := range lanNonces {
			delete(lanNonces, k)
			if len(lanNonces) < lanHandoffMaxNonces {
				break
			}
		}
	}
	lanNonces[nonce] = exp
	lanNoncesMu.Unlock()

	sig := signLANPayload("prism-lan-handoff|" + expStr + "|" + nonce + "|" + nextPath)
	return expStr + "." + nonce + "." + sig
}

func consumeLANHandoffToken(tok, nextPath string) bool {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	expStr, nonce, sig := parts[0], parts[1], parts[2]
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return false
	}
	nextPath = sanitizePrismLANNextPath(nextPath)
	if !verifyLANSignature("prism-lan-handoff|"+expStr+"|"+nonce+"|"+nextPath, sig) {
		return false
	}
	lanNoncesMu.Lock()
	until, ok := lanNonces[nonce]
	if ok {
		delete(lanNonces, nonce)
	}
	lanNoncesMu.Unlock()
	return ok && time.Now().Before(until)
}

func mintLANSessionCookieValue() string {
	expStr := strconv.FormatInt(time.Now().Add(lanSessionTTL).Unix(), 10)
	return expStr + "." + signLANPayload("prism-lan-sess|"+expStr)
}

func verifyLANSessionCookie(r *http.Request) bool {
	if isProxiedRequest(r) || !isPrivateOrLoopbackRemote(r) {
		return false
	}
	c, err := r.Cookie(lanSessionCookieName)
	if err != nil || c == nil || c.Value == "" {
		return false
	}
	expStr, sig, ok := strings.Cut(c.Value, ".")
	if !ok || expStr == "" || sig == "" {
		return false
	}
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return false
	}
	if !verifyLANSignature("prism-lan-sess|"+expStr, sig) {
		return false
	}
	return csrfSafe(r)
}

func buildPrismLANHandoffURL(nextPath string) string {
	lanOrigin := preferredPrismLANOrigin()
	if lanOrigin == "" {
		return ""
	}
	next := sanitizePrismLANNextPath(nextPath)
	tok := mintLANHandoffToken(next)
	return lanOrigin + "/web/lan-handoff?tok=" + url.QueryEscape(tok) + "&next=" + url.QueryEscape(next)
}

// maybeRedirectToLAN checks whether an already-authorized page navigation
// arriving via Cloudflare Tunnel originates from the same home LAN as this
// server. When it does, Beacon redirects straight to its LAN origin with a
// single-use signed handoff token so streaming stays local.
func (s *Server) maybeRedirectToLAN(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || !isProxiedRequest(r) {
		return false
	}
	q := r.URL.Query()
	if q.Get("nolan") == "1" {
		http.SetCookie(w, &http.Cookie{
			Name:     lanOptOutCookieName,
			Value:    "1",
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		})
		return false
	}
	if q.Get("lan") != "1" {
		if c, err := r.Cookie(lanOptOutCookieName); err == nil && c.Value == "1" {
			return false
		}
	}
	if !clientOnSameLAN(r) {
		return false
	}
	target := buildPrismLANHandoffURL(r.URL.RequestURI())
	if target == "" {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target, http.StatusFound)
	return true
}

func (s *Server) handleLANHandoff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if isProxiedRequest(r) || !isPrivateOrLoopbackRemote(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	next := sanitizePrismLANNextPath(r.URL.Query().Get("next"))
	tok := r.URL.Query().Get("tok")
	if consumeLANHandoffToken(tok, next) {
		http.SetCookie(w, &http.Cookie{
			Name:     lanSessionCookieName,
			Value:    mintLANSessionCookieValue(),
			Path:     "/",
			MaxAge:   int(lanSessionTTL.Seconds()),
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   r.TLS != nil,
		})
		http.Redirect(w, r, next, http.StatusFound)
		return
	}
	if verifyLANSessionCookie(r) || s.authorized(r) {
		http.Redirect(w, r, next, http.StatusFound)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

package libserver

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	cfAccessCertsTTL      = time.Hour
	cfAccessRotateMinWait = 30 * time.Second
	cfAccessFetchTimeout  = 10 * time.Second
	cfAccessTokenCacheMax = 256
	cfAccessTokenCacheTTL = 60 * time.Second
)

type cfJWKSet struct {
	Keys []cfJWK `json:"keys"`
}

type cfJWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type cfJWTHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type cfJWTPayload struct {
	Aud cfAudience `json:"aud"`
	Iss string     `json:"iss"`
	Exp int64      `json:"exp"`
	Nbf int64      `json:"nbf"`
}

type cfAudience []string

func (a *cfAudience) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		if single != "" {
			*a = []string{single}
		}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*a = list
	return nil
}

type cfCertCacheEntry struct {
	fetchedAt time.Time
	keys      map[string]*rsa.PublicKey
}

var (
	cfAccessMu         sync.Mutex
	cfAccessCerts      = map[string]cfCertCacheEntry{}
	cfAccessVerified   = map[string]time.Time{}
	cfAccessHTTPClient = &http.Client{Timeout: cfAccessFetchTimeout}
	cfAccessNow        = time.Now
	certsURLForTeam    = func(team string) string { return "https://" + team + "/cdn-cgi/access/certs" }
)

func normalizeCFTeam(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimSuffix(s, "/")
	s = strings.ToLower(s)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, ".") {
		s += ".cloudflareaccess.com"
	}
	return s
}

func parseCFAUDs(raw string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	}) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) cfAccessEnabled() bool {
	return normalizeCFTeam(s.opts.CFAccessTeamDomain) != "" && len(parseCFAUDs(s.opts.CFAccessAUD)) > 0
}

func extractCFAccessToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	if h := strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion")); h != "" {
		return h
	}
	if c, err := r.Cookie("CF_Authorization"); err == nil && c != nil {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func (s *Server) verifyCFAccessRequest(r *http.Request) bool {
	if !s.cfAccessEnabled() {
		return false
	}
	tok := extractCFAccessToken(r)
	if tok == "" {
		return false
	}
	return verifyCFAccessJWT(r.Context(), tok, normalizeCFTeam(s.opts.CFAccessTeamDomain), parseCFAUDs(s.opts.CFAccessAUD))
}

// isProxiedRequest reports whether r arrived through a reverse proxy / tunnel
// (Cloudflare Tunnel, Caddy, nginx) or addressed a public hostname rather than
// a raw IP / localhost / mDNS .local host. When Cloudflare Access is enabled,
// proxied requests always fail closed unless they carry a verified Access JWT
// or a configured API token.
func isProxiedRequest(r *http.Request) bool {
	if r.Header.Get("Cf-Ray") != "" ||
		r.Header.Get("Cf-Connecting-Ip") != "" ||
		r.Header.Get("X-Forwarded-For") != "" ||
		r.Header.Get("X-Forwarded-Proto") != "" ||
		r.Header.Get("X-Real-Ip") != "" {
		return true
	}
	host := strings.TrimSpace(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "" || host == "localhost" ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".lan") ||
		strings.HasSuffix(host, ".home.arpa") {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	return true
}

func csrfSafe(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

func verifyCFAccessJWT(ctx context.Context, token, team string, allowedAUDs []string) bool {
	now := cfAccessNow()
	cacheSum := sha256.Sum256([]byte(team + "|" + strings.Join(allowedAUDs, ",") + "|" + token))
	cacheKey := hex.EncodeToString(cacheSum[:])

	cfAccessMu.Lock()
	if until, ok := cfAccessVerified[cacheKey]; ok {
		if now.Before(until) {
			cfAccessMu.Unlock()
			return true
		}
		delete(cfAccessVerified, cacheKey)
	}
	cfAccessMu.Unlock()

	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return false
	}
	hdrBytes, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	payBytes, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	sigBytes, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	var hdr cfJWTHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "RS256" || hdr.Kid == "" {
		return false
	}
	var pay cfJWTPayload
	if err := json.Unmarshal(payBytes, &pay); err != nil {
		return false
	}
	nowUnix := now.Unix()
	if pay.Exp <= nowUnix || (pay.Nbf > 0 && pay.Nbf > nowUnix+30) {
		return false
	}
	if pay.Iss != "https://"+team || !audMatches(pay.Aud, allowedAUDs) {
		return false
	}
	pub, err := lookupCFAccessKey(ctx, team, hdr.Kid)
	if err != nil || pub == nil {
		return false
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sigBytes); err != nil {
		return false
	}

	until := now.Add(cfAccessTokenCacheTTL)
	if expTime := time.Unix(pay.Exp, 0); expTime.Before(until) {
		until = expTime
	}
	cfAccessMu.Lock()
	if len(cfAccessVerified) >= cfAccessTokenCacheMax {
		cfAccessVerified = map[string]time.Time{}
	}
	cfAccessVerified[cacheKey] = until
	cfAccessMu.Unlock()
	return true
}

func audMatches(tokenAUDs, allowed []string) bool {
	for _, ta := range tokenAUDs {
		for _, want := range allowed {
			if len(ta) == len(want) && subtle.ConstantTimeCompare([]byte(ta), []byte(want)) == 1 {
				return true
			}
		}
	}
	return false
}

func lookupCFAccessKey(ctx context.Context, team, kid string) (*rsa.PublicKey, error) {
	now := cfAccessNow()
	cfAccessMu.Lock()
	entry, hasCached := cfAccessCerts[team]
	if hasCached && now.Sub(entry.fetchedAt) < cfAccessCertsTTL {
		if pub, ok := entry.keys[kid]; ok {
			cfAccessMu.Unlock()
			return pub, nil
		}
		if now.Sub(entry.fetchedAt) < cfAccessRotateMinWait {
			cfAccessMu.Unlock()
			return nil, errors.New("unknown kid")
		}
	}
	cfAccessMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, cfAccessFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, certsURLForTeam(team), nil)
	if err != nil {
		return nil, err
	}
	resp, err := cfAccessHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cloudflare access certs: HTTP %d", resp.StatusCode)
	}
	var set cfJWKSet
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 256<<10)).Decode(&set); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" || k.N == "" || k.E == "" {
			continue
		}
		if pub, err := parseRSAJWK(k.N, k.E); err == nil {
			keys[k.Kid] = pub
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("no RSA keys")
	}
	cfAccessMu.Lock()
	cfAccessCerts[team] = cfCertCacheEntry{fetchedAt: cfAccessNow(), keys: keys}
	pub := keys[kid]
	cfAccessMu.Unlock()
	if pub == nil {
		return nil, errors.New("unknown kid")
	}
	return pub, nil
}

func parseRSAJWK(nB64, eB64 string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nB64)
	if err != nil || len(nBytes) == 0 {
		return nil, errors.New("bad modulus")
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(eB64)
	if err != nil || len(eBytes) == 0 {
		return nil, errors.New("bad exponent")
	}
	var e int
	for _, b := range eBytes {
		e = (e << 8) | int(b)
	}
	if e <= 1 {
		return nil, errors.New("bad exponent")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}, nil
}

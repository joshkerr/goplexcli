package subtitles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TokenActive checks expiry only. The provider authenticates the token.
func TokenActive(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || strings.ContainsAny(token, " \t\r\n") {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct{ Exp int64 }
	return err == nil && json.Unmarshal(data, &claims) == nil && claims.Exp > time.Now().Unix()
}

// Wyzie keeps signed download links out of the Wails bridge and saved choices.
type Wyzie struct {
	mu        sync.Mutex
	links     map[int]string
	transport http.RoundTripper
}

type WyzieTrack struct {
	ID                                  int `json:"-"`
	Language, Release, FileName, Source string
	DownloadCount                       int
	IsHearingImpaired                   bool
	URL                                 string
}

func (w *Wyzie) get(ctx context.Context, key, path string, params url.Values) ([]byte, error) {
	if key == "" {
		return nil, errors.New("configure a Wyzie key to search")
	}
	params.Set("key", key)
	req, err := http.NewRequestWithContext(ctx, "GET", "https://sub.wyzie.io"+path+"?"+params.Encode(), nil)
	if err != nil {
		return nil, errors.New("invalid Wyzie request")
	}
	// The key is a required query parameter. Never follow redirects or return URL errors.
	client := http.Client{Transport: w.transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("could not reach Wyzie")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 401, 403:
		return nil, errors.New("Wyzie denied access. Check the key or search again")
	case 429:
		return nil, errors.New("Wyzie request limit reached")
	default:
		return nil, errors.New("Wyzie request failed. Try OpenSubtitles")
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return nil, errors.New("invalid Wyzie response")
	}
	return data, nil
}

func (w *Wyzie) Search(ctx context.Context, key, title, year, languages string, season, episode int) ([]WyzieTrack, error) {
	title = strings.TrimSpace(title)
	langs := strings.FieldsFunc(languages, func(r rune) bool { return r == ' ' || r == ',' || r == ';' })
	if title == "" || len(langs) == 0 {
		return nil, errors.New("enter a title and language code")
	}
	data, err := w.get(ctx, key, "/api/tmdb/search", url.Values{"q": {title}})
	if err != nil {
		return nil, err
	}
	var page struct {
		Results []struct {
			ID                                           int
			MediaType, Title, OriginalTitle, ReleaseYear string
		}
	}
	if json.Unmarshal(data, &page) != nil {
		return nil, errors.New("invalid Wyzie title response")
	}
	kind := "movie"
	if season >= 0 {
		kind = "tv"
	}
	id, score := 0, -1
	for _, r := range page.Results {
		if r.MediaType != kind || r.ID <= 0 {
			continue
		}
		rank := 0
		if strings.EqualFold(r.Title, title) || strings.EqualFold(r.OriginalTitle, title) {
			rank += 2
		}
		if kind == "movie" && year != "" && r.ReleaseYear == year {
			rank++
		}
		if rank > score {
			id, score = r.ID, rank
		}
	}
	if id == 0 {
		return []WyzieTrack{}, nil
	}
	args := url.Values{"id": {strconv.Itoa(id)}, "format": {"srt"}, "limit": {"50"}, "language": {strings.Join(langs, ",")}}
	if season >= 0 {
		args.Set("season", strconv.Itoa(season))
		args.Set("episode", strconv.Itoa(episode))
	}
	data, err = w.get(ctx, key, "/search", args)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		WyzieTrack
		FileID string `json:"id"`
	}
	if json.Unmarshal(data, &rows) != nil {
		return nil, errors.New("invalid Wyzie search response")
	}
	var tracks []WyzieTrack
	links := map[int]string{}
	for _, r := range rows {
		u, err := url.Parse(r.URL)
		if err != nil || u.Scheme != "https" || u.Host != "sub.wyzie.io" || u.User != nil || !strings.HasPrefix(u.Path, "/c/") || r.FileID == "" {
			continue
		}
		// Negative IDs separate providers and stay within JavaScript integer precision.
		digest := sha256.Sum256([]byte(args.Get("id") + "|" + args.Get("season") + "|" + args.Get("episode") + "|" + r.Source + "|" + r.FileID + "|" + r.Language))
		r.ID = -1 - int(binary.BigEndian.Uint64(digest[:8])>>12)
		if _, ok := links[r.ID]; ok {
			continue
		}
		links[r.ID] = r.URL
		r.URL = ""
		if r.Release == "" {
			r.Release = r.FileName
		}
		if r.Release == "" {
			r.Release = "Wyzie " + r.FileID
		}
		tracks = append(tracks, r.WyzieTrack)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.links == nil || len(w.links)+len(links) > 500 {
		w.links = map[int]string{}
	}
	for k, v := range links {
		w.links[k] = v
	}
	return tracks, nil
}

func (w *Wyzie) Download(ctx context.Context, key string, id int) ([]byte, error) {
	w.mu.Lock()
	link := w.links[id]
	w.mu.Unlock()
	if link == "" {
		return nil, errors.New("Wyzie link unavailable. Search again")
	}
	u, _ := url.Parse(link)
	args := u.Query()
	args.Set("to", "srt")
	data, err := w.get(ctx, key, u.EscapedPath(), args)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(data, []byte("-->")) {
		return nil, errors.New("Wyzie returned no SRT cues")
	}
	return data, nil
}

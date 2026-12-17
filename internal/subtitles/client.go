// Package subtitles looks up downloadable SRT tracks on OpenSubtitles.com.
package subtitles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	key, agent string
	Token      string
	http       *http.Client
}

func New(key, version string) *Client {
	return &Client{key: key, agent: "GoPlex v" + version, http: &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 || r.URL.Scheme != "https" {
				return errors.New("invalid subtitle redirect")
			}
			if via[0].Header.Get("Api-Key") != "" {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}}
}

type Match struct {
	FileID    int    `json:"fileId"`
	Language  string `json:"language"`
	Release   string `json:"release"`
	Downloads int    `json:"downloads"`
	SDH       bool   `json:"sdh"`
}

func (c *Client) Search(ctx context.Context, title, languages string, year int, season, episode int64) ([]Match, error) {
	title = strings.TrimSpace(title)
	langs := strings.FieldsFunc(strings.ToLower(languages), func(r rune) bool { return r == ' ' || r == ',' || r == ';' })
	if title == "" || len(langs) == 0 {
		return nil, errors.New("enter a title and a language code")
	}
	params := url.Values{"query": {title}, "languages": {strings.Join(langs, ",")}, "order_by": {"download_count"}, "order_direction": {"desc"}}
	if season >= 0 {
		params.Set("type", "episode")
		params.Set("season_number", strconv.FormatInt(season, 10))
		params.Set("episode_number", strconv.FormatInt(episode, 10))
	} else {
		params.Set("type", "movie")
		if year > 0 {
			params.Set("year", strconv.Itoa(year))
		}
	}
	var page struct {
		Data []struct {
			Attributes struct {
				Language, Release string
				Downloads         int  `json:"download_count"`
				SDH               bool `json:"hearing_impaired"`
				Files             []struct {
					ID   int    `json:"file_id"`
					Name string `json:"file_name"`
				}
			}
		}
	}
	if err := c.api(ctx, "subtitles?"+params.Encode(), nil, &page); err != nil {
		return nil, err
	}
	out := []Match{}
	seen := map[int]bool{}
	for _, row := range page.Data {
		a := row.Attributes
		for _, f := range a.Files {
			if f.ID <= 0 || seen[f.ID] {
				continue
			}
			seen[f.ID] = true
			release := strings.TrimSpace(a.Release)
			if release == "" {
				release = f.Name
			}
			out = append(out, Match{f.ID, a.Language, release, a.Downloads, a.SDH})
		}
	}
	return out, nil
}

func (c *Client) Download(ctx context.Context, id int) ([]byte, error) {
	var link struct{ Link string }
	body, _ := json.Marshal(map[string]any{"file_id": id, "sub_format": "srt"})
	if err := c.api(ctx, "download", body, &link); err != nil {
		return nil, err
	}
	// Signed links use a different host. Do not send credentials or log the URL.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.Link, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.Host == "" {
		return nil, errors.New("invalid subtitle download link")
	}
	data, err := c.read(req)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(data, []byte("-->")) {
		return nil, errors.New("download contains no SRT cues")
	}
	return data, nil
}

var errDenied = errors.New("OpenSubtitles denied access. Check your API key or sign-in")

func (c *Client) Login(ctx context.Context, username, password string) (string, error) {
	body, _ := json.Marshal(map[string]string{"username": strings.TrimSpace(username), "password": password})
	var out struct{ Token string }
	if err := c.api(ctx, "login", body, &out); err != nil {
		return "", err
	}
	if !TokenActive(out.Token) {
		return "", errors.New("OpenSubtitles returned an invalid session")
	}
	return out.Token, nil
}

func (c *Client) api(ctx context.Context, path string, body []byte, out any) error {
	if c.key == "" {
		return errors.New("add an OpenSubtitles API key to search")
	}
	if path != "login" && TokenActive(c.Token) {
		err := c.request(ctx, path, body, out, c.Token)
		if !errors.Is(err, errDenied) {
			return err
		}
	}
	return c.request(ctx, path, body, out, "")
}

func (c *Client) request(ctx context.Context, path string, body []byte, out any, token string) error {
	base := "https://api.opensubtitles.com/api/v1/"
	if token != "" {
		base = "https://vip-api.opensubtitles.com/api/v1/"
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Api-Key", c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	data, err := c.read(req)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, out) != nil {
		return errors.New("unexpected OpenSubtitles response")
	}
	return nil
}

func (c *Client) read(req *http.Request) ([]byte, error) {
	req.Header.Set("User-Agent", c.agent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("could not reach OpenSubtitles")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 401, 403:
		return nil, errDenied
	case 406:
		return nil, errors.New("OpenSubtitles daily download limit reached")
	case 429:
		return nil, errors.New("too many OpenSubtitles requests. Try again shortly")
	default:
		return nil, fmt.Errorf("OpenSubtitles returned HTTP %d", resp.StatusCode)
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return nil, errors.New("could not read the subtitle response")
	}
	return data, nil
}

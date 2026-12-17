package subtitles

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func TestSearch(t *testing.T) {
	for _, episode := range []bool{false, true} {
		c := New("test", "1.0")
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			q := r.URL.Query()
			if r.Header.Get("Api-Key") != "test" || q.Get("languages") != "en,fr" || q.Get("query") != "A & B" {
				t.Error("missing credentials or invalid query")
			}
			if episode {
				if q.Get("season_number") != "2" || q.Get("episode_number") != "3" || q.Has("year") || q.Get("type") != "episode" {
					t.Errorf("episode %v", q)
				}
			} else if q.Has("season_number") || q.Get("year") != "2016" || q.Get("type") != "movie" {
				t.Errorf("movie %v", q)
			}
			return response(`{"data":[{"attributes":{"language":"en","hearing_impaired":true,"files":[{"file_id":15,"file_name":"Movie.srt"},{"file_id":15}]}},{"attributes":{"files":[]}}]}`), nil
		})
		season := int64(-1)
		if episode {
			season = 2
		}
		matches, err := c.Search(context.Background(), "A & B", "EN, fr", 2016, season, 3)
		if err != nil || len(matches) != 1 || matches[0].FileID != 15 || matches[0].Release != "Movie.srt" || !matches[0].SDH {
			t.Fatalf("%+v %v", matches, err)
		}
	}
}

func TestDownload(t *testing.T) {
	c := New("test", "1.0")
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.opensubtitles.com" {
			var body struct {
				ID     int    `json:"file_id"`
				Format string `json:"sub_format"`
			}
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body.ID != 12 || body.Format != "srt" {
				t.Error("invalid download request")
			}
			return response(`{"link":"https://files.example/movie.srt"}`), nil
		}
		if r.Header.Get("Api-Key") != "" || r.Header.Get("User-Agent") == "" {
			t.Error("unexpected file request headers")
		}
		return response("1\n00:00:01,000 --> 00:00:02,000\nTest\n"), nil
	})
	if _, err := c.Download(context.Background(), 12); err != nil {
		t.Fatal(err)
	}
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		return response(`{"link":"http://files.example/movie.srt"}`), nil
	})
	if _, err := c.Download(context.Background(), 12); err == nil {
		t.Error("allowed insecure download link")
	}
}

package subtitles

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type wyzieTransport func(*http.Request) (*http.Response, error)

func (f wyzieTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWyzie(t *testing.T) {
	for _, season := range []int{-1, 2} {
		w := Wyzie{transport: wyzieTransport(func(r *http.Request) (*http.Response, error) {
			q := r.URL.Query()
			if r.URL.Host != "sub.wyzie.io" || q.Get("key") != "test" || r.Header.Get("Authorization") != "" {
				t.Fatal("unexpected credentials")
			}
			var body string
			switch r.URL.Path {
			case "/api/tmdb/search":
				body = `{"results":[{"id":1,"mediaType":"tv","title":"Show"},{"id":2,"mediaType":"movie","title":"Show","releaseYear":"1990"},{"id":3,"mediaType":"movie","title":"Show","releaseYear":"2016"}]}`
			case "/search":
				if q.Get("language") != "en,fr" || q.Get("format") != "srt" {
					t.Error("wrong filters")
				}
				if season >= 0 {
					if q.Get("episode") != "5" || q.Get("season") != "2" || q.Get("id") != "1" {
						t.Error("wrong episode")
					}
				} else if q.Get("id") != "3" || q.Has("episode") || q.Has("season") {
					t.Error("wrong movie")
				}
				body = `[{"id":"42","source":"charlie","language":"en","url":"https://sub.wyzie.io/c/track?tok=test","fileName":"Film.srt"},{"id":"43","source":"other","language":"en","url":"https://example.org/c/bad"}]`
			case "/c/track":
				if q.Get("tok") != "test" || q.Get("to") != "srt" {
					t.Error("missing SRT parameters")
				}
				body = "00:00:01,000 --> 00:00:03,000\nHello"
			default:
				t.Fatal("unexpected request")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		rows, err := w.Search(context.Background(), "test", "Show", "2016", "en, fr", season, 5)
		if err != nil || len(rows) != 1 || rows[0].ID >= 0 || rows[0].Release != "Film.srt" || rows[0].URL != "" {
			t.Fatal("unexpected results", err)
		}
		if _, err := w.Download(context.Background(), "test", rows[0].ID); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Download(context.Background(), "test", 0); err == nil {
			t.Fatal("unissued ID accepted")
		}
	}
}
func TestWyzieRedactsRequestErrors(t *testing.T) {
	w := Wyzie{transport: wyzieTransport(func(r *http.Request) (*http.Response, error) { return nil, errors.New(r.URL.String()) })}
	_, err := w.Search(context.Background(), "hidden", "Movie", "", "en", -1, 0)
	if err == nil || strings.Contains(err.Error(), "hidden") {
		t.Fatal("key exposed")
	}
}
func TestTokenExpiry(t *testing.T) {
	if TokenActive("malformed") || TokenActive("a.eyJleHAiOjF9.b") || !TokenActive("a.eyJleHAiOjQxMDI0NDQ4MDB9.b") {
		t.Fatal("unexpected session expiry")
	}
}

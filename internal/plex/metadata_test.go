package plex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestGetMetadataDetailMovieAndShow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("X-Plex-Token") != "tok123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/library/metadata/10":
			_, _ = w.Write([]byte(`{
				"MediaContainer": {
					"Metadata": [{
						"key": "/library/metadata/10",
						"title": "Dune",
						"tagline": "It begins.",
						"summary": "A mythic hero's journey.",
						"year": 2021,
						"duration": 9300000,
						"rating": 8.1,
						"audienceRating": 9.0,
						"contentRating": "PG-13",
						"studio": "Legendary",
						"thumb": "/library/metadata/10/thumb/1",
						"art": "/library/metadata/10/art/1",
						"Image": [
							{"type": "coverPoster", "url": "/library/metadata/10/thumb/1"},
							{"type": "clearLogo", "url": "/library/metadata/10/clearLogo/1"}
						],
						"Director": [{"tag": "Denis Villeneuve"}],
						"Genre": [{"tag": "Sci-Fi"}, {"tag": "Adventure"}],
						"Role": [{"tag": "Timothée Chalamet"}, {"tag": "Rebecca Ferguson"}]
					}]
				}
			}`))
		case "/library/metadata/200":
			_, _ = w.Write([]byte(`{
				"MediaContainer": {
					"Metadata": [{
						"key": "/library/metadata/200",
						"grandparentKey": "/library/metadata/20",
						"title": "Pilot",
						"summary": "Episode summary."
					}]
				}
			}`))
		case "/library/metadata/20":
			_, _ = w.Write([]byte(`{
				"MediaContainer": {
					"Metadata": [{
						"key": "/library/metadata/20",
						"title": "Severance",
						"tagline": "We're people, not parts of people.",
						"summary": "Mark leads a team of office workers.",
						"year": 2022,
						"rating": 8.7,
						"audienceRating": 9.2,
						"contentRating": "TV-MA",
						"studio": "Apple TV+",
						"thumb": "/library/metadata/20/thumb/1",
						"art": "/library/metadata/20/art/1",
						"Image": [
							{"type": "clearLogo", "url": "https://metadata-static.plex.tv/logo.png"}
						],
						"Genre": [{"tag": "Drama"}, {"tag": "Mystery"}],
						"Role": [{"tag": "Adam Scott"}]
					}]
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := NewWithName(srv.URL, "tok123", "HomePlex")
	if err != nil {
		t.Fatal(err)
	}

	movie, err := c.GetMetadataDetail(context.Background(), "/library/metadata/10", false)
	if err != nil {
		t.Fatalf("movie detail: %v", err)
	}
	if movie.Tagline != "It begins." || movie.ClearLogo != "/library/metadata/10/clearLogo/1" {
		t.Fatalf("unexpected movie detail: %+v", movie)
	}
	if movie.AudienceRating < 8.9 || movie.AudienceRating > 9.1 {
		t.Fatalf("unexpected audience rating: %v", movie.AudienceRating)
	}
	if !reflect.DeepEqual(movie.Directors, []string{"Denis Villeneuve"}) {
		t.Fatalf("directors = %v", movie.Directors)
	}

	show, err := c.GetMetadataDetail(context.Background(), "/library/metadata/200", true)
	if err != nil {
		t.Fatalf("show detail via grandparent: %v", err)
	}
	if show.Title != "Severance" || show.Tagline != "We're people, not parts of people." {
		t.Fatalf("expected grandparent show metadata, got %+v", show)
	}
	if show.ClearLogo != "https://metadata-static.plex.tv/logo.png" {
		t.Fatalf("clearLogo = %q", show.ClearLogo)
	}
}

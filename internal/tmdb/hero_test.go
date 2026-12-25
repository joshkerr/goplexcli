package tmdb

import (
	"context"
	"net/http"
	"reflect"
	"testing"
)

func TestBestHeroAssetPickers(t *testing.T) {
	backdrops := []ImageAsset{
		{FilePath: "/en-hi.jpg", ISO6391: "en", VoteAverage: 9.5},
		{FilePath: "/plain-lo.jpg", ISO6391: "", VoteAverage: 5.0},
		{FilePath: "/plain-hi.jpg", ISO6391: "", VoteAverage: 8.4},
	}
	if got := bestBackdrop(backdrops, "/fallback.jpg"); got != "/plain-hi.jpg" {
		t.Fatalf("bestBackdrop = %q, want /plain-hi.jpg", got)
	}
	if got := bestBackdrop(nil, "/fallback.jpg"); got != "/fallback.jpg" {
		t.Fatalf("bestBackdrop fallback = %q", got)
	}

	logos := []ImageAsset{
		{FilePath: "/fr.png", ISO6391: "fr", VoteAverage: 10, Width: 2000},
		{FilePath: "/en.svg", ISO6391: "en", VoteAverage: 10, Width: 2000},
		{FilePath: "/null.png", ISO6391: "", VoteAverage: 9.5, Width: 1000},
		{FilePath: "/en-sm.png", ISO6391: "en", VoteAverage: 6.0, Width: 800},
		{FilePath: "/en-lg.png", ISO6391: "en", VoteAverage: 6.0, Width: 1400},
	}
	if got := bestLogo(logos); got != "/en-lg.png" {
		t.Fatalf("bestLogo = %q, want /en-lg.png", got)
	}

	videos := []VideoRef{
		{Key: "vimeo123", Site: "Vimeo", Type: "Trailer", Official: true, ISO6391: "en"},
		{Key: "teaser1", Site: "YouTube", Type: "Teaser", Official: true, ISO6391: "en"},
		{Key: "unofficial", Site: "YouTube", Type: "Trailer", Official: false, ISO6391: "en"},
		{Key: "officialDE", Site: "YouTube", Type: "Trailer", Official: true, ISO6391: "de"},
		{Key: "officialEN", Site: "YouTube", Type: "Trailer", Official: true, ISO6391: "en"},
	}
	if got := bestTrailerKey(videos); got != "officialEN" {
		t.Fatalf("bestTrailerKey = %q, want officialEN", got)
	}
}

func TestHeroMovieAndTV(t *testing.T) {
	_, c, _ := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/movie/603":
			if r.URL.Query().Get("append_to_response") != "credits,release_dates,images,videos" ||
				r.URL.Query().Get("include_image_language") != "en,null" {
				http.Error(w, "bad query", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{
				"id": 603, "title": "The Matrix", "tagline": "Free your mind.",
				"overview": "A hacker learns the truth.", "release_date": "1999-03-30",
				"runtime": 136, "vote_average": 8.2,
				"poster_path": "/matrix-p.jpg", "backdrop_path": "/matrix-default.jpg",
				"genres": [{"name": "Action"}, {"name": "Sci-Fi"}],
				"production_companies": [{"name": "Warner Bros."}],
				"credits": {
					"cast": [{"name": "Keanu Reeves"}, {"name": "Carrie-Anne Moss"}],
					"crew": [{"name": "Lana Wachowski", "job": "Director"}]
				},
				"release_dates": {"results": [{"iso_3166_1": "US", "release_dates": [{"certification": "R"}]}]},
				"images": {
					"backdrops": [{"file_path": "/matrix-clean.jpg", "iso_639_1": "", "vote_average": 8.8}],
					"logos": [{"file_path": "/matrix-logo.png", "iso_639_1": "en", "vote_average": 7.5, "width": 1200}]
				},
				"videos": {"results": [{"key": "vKQi3bBA1y8", "site": "YouTube", "type": "Trailer", "official": true, "iso_639_1": "en"}]}
			}`))
		case "/tv/1396":
			if r.URL.Query().Get("append_to_response") != "credits,content_ratings,images,videos" ||
				r.URL.Query().Get("include_image_language") != "en,null" {
				http.Error(w, "bad query", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{
				"id": 1396, "name": "Breaking Bad", "tagline": "Remember my name.",
				"overview": "A chemistry teacher turns to crime.",
				"first_air_date": "2008-01-20", "last_air_date": "2013-09-29",
				"status": "Ended", "episode_run_time": [47], "vote_average": 8.9,
				"poster_path": "/bb-p.jpg", "backdrop_path": "/bb-default.jpg",
				"genres": [{"name": "Drama"}, {"name": "Crime"}],
				"networks": [{"name": "AMC"}],
				"created_by": [{"name": "Vince Gilligan"}],
				"credits": {"cast": [{"name": "Bryan Cranston"}]},
				"content_ratings": {"results": [{"iso_3166_1": "US", "rating": "TV-MA"}]},
				"images": {
					"backdrops": [{"file_path": "/bb-clean.jpg", "iso_639_1": "", "vote_average": 9.1}],
					"logos": [{"file_path": "/bb-logo.png", "iso_639_1": "en", "vote_average": 8.1, "width": 1000}]
				},
				"videos": {"results": [{"key": "HhesaQXLuRY", "site": "YouTube", "type": "Trailer", "official": true, "iso_639_1": "en"}]}
			}`))
		default:
			http.NotFound(w, r)
		}
	})

	m, err := c.HeroMovie(context.Background(), 603)
	if err != nil {
		t.Fatalf("HeroMovie: %v", err)
	}
	if m.BackdropPath != "/matrix-clean.jpg" || m.LogoPath != "/matrix-logo.png" || m.TrailerKey != "vKQi3bBA1y8" {
		t.Fatalf("unexpected HeroMovie assets: %+v", m)
	}
	if m.Certification != "R" || m.Tagline != "Free your mind." || !reflect.DeepEqual(m.Directors, []string{"Lana Wachowski"}) {
		t.Fatalf("unexpected HeroMovie fields: %+v", m)
	}

	tv, err := c.HeroTV(context.Background(), 1396)
	if err != nil {
		t.Fatalf("HeroTV: %v", err)
	}
	if tv.BackdropPath != "/bb-clean.jpg" || tv.LogoPath != "/bb-logo.png" || tv.TrailerKey != "HhesaQXLuRY" {
		t.Fatalf("unexpected HeroTV assets: %+v", tv)
	}
	if tv.Year != 2008 || tv.EndYear != 2013 || tv.Status != "Ended" || tv.Certification != "TV-MA" {
		t.Fatalf("unexpected HeroTV lifecycle: %+v", tv)
	}
	if !reflect.DeepEqual(tv.Creators, []string{"Vince Gilligan"}) || !reflect.DeepEqual(tv.Networks, []string{"AMC"}) {
		t.Fatalf("unexpected HeroTV credits: %+v", tv)
	}
}

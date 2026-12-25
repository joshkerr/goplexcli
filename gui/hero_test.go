package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/plex"
	"github.com/joshkerr/goplexcli/internal/tmdb"
)

func TestGetHeroSlidesMoviesPrefersUnwatchedNewest(t *testing.T) {
	a := NewApp()
	a.setMedia(&cache.Cache{Media: []plex.MediaItem{
		{Key: "m-watched-newest", Type: "movie", Title: "Watched Newest", AddedAt: 900, ViewCount: 1},
		{Key: "m-unwatched-1", Type: "movie", Title: "Unwatched Old", AddedAt: 100},
		{Key: "m-unwatched-2", Type: "movie", Title: "Unwatched Mid", AddedAt: 300},
		{Key: "m-unwatched-3", Type: "movie", Title: "Unwatched New", AddedAt: 500},
		{Key: "m-inprog", Type: "movie", Title: "In Progress", AddedAt: 400, Duration: 1000, ViewOffset: 300},
		{Key: "m-watched-older", Type: "movie", Title: "Watched Older", AddedAt: 200, ViewCount: 2},
		{Key: "ep", Type: "episode", Title: "Ignored Episode", ParentTitle: "Show", AddedAt: 9999},
	}})

	slides := a.GetHeroSlides("movies")
	if len(slides) != 5 {
		t.Fatalf("got %d slides, want 5", len(slides))
	}
	wantKeys := []string{"m-unwatched-3", "m-inprog", "m-unwatched-2", "m-unwatched-1", "m-watched-newest"}
	gotKeys := make([]string, len(slides))
	for i, s := range slides {
		gotKeys[i] = s.Key
	}
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Fatalf("movie hero order = %v, want %v", gotKeys, wantKeys)
	}
	if slides[1].PlayLabel != "Resume" || !slides[1].PlayResume {
		t.Errorf("in-progress movie should resume: %+v", slides[1])
	}
	if slides[4].PlayLabel != "Watch again" {
		t.Errorf("watched movie playLabel = %q, want Watch again", slides[4].PlayLabel)
	}
}

func TestGetHeroSlidesShowsAndNextPlay(t *testing.T) {
	a := NewApp()
	a.setMedia(&cache.Cache{Media: []plex.MediaItem{
		// Finished show with newest timestamp should rank behind unwatched shows.
		{Key: "f1", Type: "episode", Title: "Finale", ParentTitle: "Finished Show", ParentIndex: 1, Index: 1, AddedAt: 900, ViewCount: 1},
		// Show with an in-progress episode.
		{Key: "p1", Type: "episode", Title: "Ep 1", ParentTitle: "Progress Show", ParentIndex: 1, Index: 1, AddedAt: 100, ViewCount: 1, LastViewedAt: 10},
		{Key: "p2", Type: "episode", Title: "Ep 2", ParentTitle: "Progress Show", ParentIndex: 1, Index: 2, AddedAt: 400, Duration: 1000, ViewOffset: 500, LastViewedAt: 20},
		// Show with watched S1E1, next-up S1E2 + S1E3 queued.
		{Key: "n1", Type: "episode", Title: "Ep 1", ParentTitle: "NextUp Show", ParentIndex: 1, Index: 1, AddedAt: 200, ViewCount: 1, LastViewedAt: 50},
		{Key: "n2", Type: "episode", Title: "Ep 2", ParentTitle: "NextUp Show", ParentIndex: 1, Index: 2, AddedAt: 500},
		{Key: "n3", Type: "episode", Title: "Ep 3", ParentTitle: "NextUp Show", ParentIndex: 1, Index: 3, AddedAt: 501},
		// Brand-new show with a special (season 0) that should be deferred behind S1E1.
		{Key: "u0", Type: "episode", Title: "Special", ParentTitle: "Fresh Show", ParentIndex: 0, Index: 1, AddedAt: 300},
		{Key: "u1", Type: "episode", Title: "Pilot", ParentTitle: "Fresh Show", ParentIndex: 1, Index: 1, AddedAt: 301},
	}})

	slides := a.GetHeroSlides("tv-shows")
	if len(slides) != 4 {
		t.Fatalf("got %d shows, want 4", len(slides))
	}
	wantTitles := []string{"NextUp Show", "Progress Show", "Fresh Show", "Finished Show"}
	for i, want := range wantTitles {
		if slides[i].Title != want {
			t.Fatalf("slide[%d].Title = %q, want %q", i, slides[i].Title, want)
		}
	}
	// NextUp Show queues S01E02 and S01E03.
	if slides[0].PlayLabel != "Play S01E02" || !reflect.DeepEqual(slides[0].PlayKeys, []string{"n2", "n3"}) || slides[0].PlayResume {
		t.Errorf("NextUp Show play = (%q, %v, resume=%v)", slides[0].PlayLabel, slides[0].PlayKeys, slides[0].PlayResume)
	}
	// Progress Show resumes S01E02 (single key so mpv seeks).
	if slides[1].PlayLabel != "Resume S01E02" || !reflect.DeepEqual(slides[1].PlayKeys, []string{"p2"}) || !slides[1].PlayResume {
		t.Errorf("Progress Show play = (%q, %v, resume=%v)", slides[1].PlayLabel, slides[1].PlayKeys, slides[1].PlayResume)
	}
	// Fresh Show skips Special (S0) and starts at S01E01.
	if slides[2].PlayLabel != "Play S01E01" || !reflect.DeepEqual(slides[2].PlayKeys, []string{"u1"}) {
		t.Errorf("Fresh Show play = (%q, %v)", slides[2].PlayLabel, slides[2].PlayKeys)
	}
	// Finished Show offers Play again.
	if slides[3].PlayLabel != "Play again" {
		t.Errorf("Finished Show playLabel = %q, want Play again", slides[3].PlayLabel)
	}
}

func TestGetHeroEnrichmentMergesPlexAndTMDB(t *testing.T) {
	useTempConfigDir(t)

	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"MediaContainer": {
				"Metadata": [{
					"key": "/library/metadata/10",
					"title": "The Matrix",
					"tagline": "Plex tagline",
					"summary": "Plex summary",
					"audienceRating": 8.9,
					"Image": [{"type": "clearLogo", "url": "/library/metadata/10/clearLogo/1"}]
				}]
			}
		}`))
	}))
	defer plexSrv.Close()

	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/search/movie":
			_, _ = w.Write([]byte(`{"results": [{"id": 603, "release_date": "1999-03-30"}]}`))
		case "/movie/603":
			_, _ = w.Write([]byte(`{
				"id": 603, "title": "The Matrix", "tagline": "Free your mind.",
				"overview": "TMDB overview.", "release_date": "1999-03-30",
				"runtime": 136, "vote_average": 8.2,
				"poster_path": "/m-poster.jpg", "backdrop_path": "/m-bd.jpg",
				"images": {
					"backdrops": [{"file_path": "/m-clean.jpg", "iso_639_1": "", "vote_average": 9.0}],
					"logos": [{"file_path": "/m-logo.png", "iso_639_1": "en", "vote_average": 8.0, "width": 1000}]
				},
				"videos": {"results": [{"key": "vKQi3bBA1y8", "site": "YouTube", "type": "Trailer", "official": true, "iso_639_1": "en"}]}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tmdbSrv.Close()

	origFactory := newHeroTMDBClient
	newHeroTMDBClient = func(cfg *config.Config, cacheDir string) (*tmdb.Client, error) {
		c := tmdb.New(cfg.TMDBAPIKey, nil)
		c.SetBaseURL(tmdbSrv.URL)
		c.SetRateLimit(0)
		return c, nil
	}
	defer func() { newHeroTMDBClient = origFactory }()

	a := NewApp()
	a.mu.Lock()
	a.cfg = &config.Config{TMDBAPIKey: "fake-tmdb-key"}
	a.mu.Unlock()
	a.setMedia(&cache.Cache{Media: []plex.MediaItem{
		{Key: "/library/metadata/10", Type: "movie", Title: "The Matrix", Year: 1999, ServerURL: plexSrv.URL, ServerName: "HomePlex"},
	}})

	got := a.GetHeroEnrichment("/library/metadata/10")
	if got.Tagline != "Free your mind." {
		t.Fatalf("tagline = %q, want TMDB tagline", got.Tagline)
	}
	if !strings.HasSuffix(got.LogoURL, "/m-logo.png") {
		t.Fatalf("logoURL = %q", got.LogoURL)
	}
	if !strings.HasSuffix(got.BackdropURL, "/m-clean.jpg") {
		t.Fatalf("backdropURL = %q", got.BackdropURL)
	}
	if got.TrailerKey != "vKQi3bBA1y8" {
		t.Fatalf("trailerKey = %q", got.TrailerKey)
	}
	// Plex audience rating preserved alongside TMDB rating!
	if got.AudienceRating < 8.8 || got.AudienceRating > 9.0 {
		t.Fatalf("audienceRating = %v, want ~8.9 from Plex", got.AudienceRating)
	}
}

func TestPosterCacheRawClearLogo(t *testing.T) {
	useTempConfigDir(t)
	var gotPath, gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.URL.Query().Get("X-Plex-Token")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("pngbytes"))
	}))
	defer srv.Close()

	p := newPosterCache(srv.Client())
	u := p.register(posterSource{
		ServerURL: srv.URL,
		ThumbPath: "/library/metadata/10/clearLogo/1",
		Token:     "secret",
		Raw:       true,
	})
	rec := httptest.NewRecorder()
	p.serve(rec, httptest.NewRequest("GET", u, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if gotPath != "/library/metadata/10/clearLogo/1" || gotToken != "secret" {
		t.Fatalf("raw fetch path=%q token=%q", gotPath, gotToken)
	}
}

func TestOpenExternalURLRejectsUnsafeSchemes(t *testing.T) {
	a := NewApp()
	for _, bad := range []string{"", "http://example.com", "javascript:alert(1)", "file:///etc/passwd"} {
		if err := a.OpenExternalURL(bad); err == nil {
			t.Errorf("expected error for unsafe URL %q", bad)
		}
	}
}

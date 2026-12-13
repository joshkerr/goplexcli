package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/plex"
)

func TestMovieBrowseFilters(t *testing.T) {
	now := time.Now().Unix()
	a := NewApp()
	a.setMedia(&cache.Cache{Media: []plex.MediaItem{
		{Type: "movie", Key: "eligible", ServerName: "NAS", Year: 2020, AddedAt: now, Genre: "Action, Comedy", Rating: 7.8, AudioLanguages: "ja, en", ViewOffset: 50, Duration: 100},
		{Type: "movie", Key: "missing", ServerName: "Other", Year: 2019},
	}})
	opts := BrowseOptions{Genre: "Action", MinRating: 7, Watch: "progress", Year: 2020, Language: "ja", Server: "NAS", AddedDays: 7}
	if got := a.ListCategory("movies", opts); len(got) != 1 || got[0].Key != "eligible" {
		t.Fatalf("combined filters: %+v", got)
	}
	for _, exclude := range []BrowseOptions{{Watch: "watched"}, {Genre: "Western"}, {Server: "Office"}, {MinRating: 8}, {Year: 2024}, {Language: "es"}} {
		if got := a.ListCategory("movies", exclude); len(got) != 0 {
			t.Errorf("unexpected match %+v for %+v", got, exclude)
		}
	}
	want := BrowseChoices{Servers: []string{"NAS", "Other"}, Years: []int{2020, 2019}, Languages: []string{"en", "ja"}}
	if got := a.BrowseChoices(); !reflect.DeepEqual(got, want) {
		t.Fatalf("choices %+v", got)
	}
}

func TestSeriesFiltersAndSearch(t *testing.T) {
	a := NewApp()
	a.setMedia(&cache.Cache{Media: []plex.MediaItem{
		{Type: "episode", ParentTitle: "Voyage", Title: "First", ServerName: "Old", ViewCount: 1, AddedAt: 1},
		{Type: "episode", ParentTitle: "Voyage", Title: "Second", ServerName: "New", AddedAt: time.Now().Unix()},
		{Type: "movie", Key: "film", Title: "Voyage home"},
	}})
	if cards := a.ListCategory("tv-shows", BrowseOptions{Server: "Old", AddedDays: 7}); len(cards) != 0 {
		t.Fatal("matched criteria on different episodes")
	}
	cards := a.ListCategory("tv-shows", BrowseOptions{Watch: "progress", Server: "New", AddedDays: 7})
	if len(cards) != 1 || cards[0].EpisodeCount != 2 {
		t.Fatalf("lost episodes: %+v", cards)
	}
	hits := a.Search("voyage")
	if len(hits) != 2 || hits[0].Key != "show:Voyage" || hits[1].Key != "film" || hits[0].EpisodeCount != 2 {
		t.Fatalf("search %+v", hits)
	}
}

func TestZoomPosterUsesBoundedRenditions(t *testing.T) {
	useTempConfigDir(t)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if q.Get("width") != "640" || q.Get("height") != "960" {
			t.Errorf("unexpected dimensions %v", q)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("image"))
	}))
	defer upstream.Close()
	p := newPosterCache(upstream.Client())
	u := p.register(posterSource{ServerURL: upstream.URL, ThumbPath: "/one", Width: 320, Height: 480})
	id := posterIDFromURL(u)
	if p.rendition(id, "100000") != id || p.rendition(id, "960") == id {
		t.Fatal("invalid poster tier selection")
	}
	p.warm([]string{u + "?w=640"})
	rec := httptest.NewRecorder()
	p.serve(rec, httptest.NewRequest("GET", u+"?w=640", nil))
	if rec.Code != 200 || requests.Load() != 1 {
		t.Fatalf("status %d, requests %d", rec.Code, requests.Load())
	}
}

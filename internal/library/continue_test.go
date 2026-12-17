package library

import (
	"testing"

	"github.com/joshkerr/goplexcli/internal/plex"
)

func TestContinueWatchingInjectsNextUp(t *testing.T) {
	ep := func(id, show string, season, n int64) plex.MediaItem {
		return plex.MediaItem{
			Key: "/local/metadata/" + id, Type: "episode", Title: "Ep " + id,
			ParentTitle: show, ParentIndex: season, Index: n, Duration: 1000,
		}
	}
	movie := plex.MediaItem{
		Key: "/local/metadata/movie", Type: "movie", Title: "Die Hard 2",
		Duration: 10000, ViewOffset: 3000, LastViewedAt: 200,
	}
	s4e1 := ep("w1", "The West Wing", 4, 1)
	s4e2 := ep("w2", "The West Wing", 4, 2)
	s4e2.ViewCount = 1
	s4e2.LastViewedAt = 100
	s4e3 := ep("w3", "The West Wing", 4, 3)
	special := ep("w0", "The West Wing", 0, 1)
	other := ep("o1", "Other Show", 1, 1)
	other.ViewCount = 1
	other.LastViewedAt = 150
	other2 := ep("o2", "Other Show", 1, 2)
	other2.ViewOffset = 500
	other2.LastViewedAt = 180
	allWatched := ep("a1", "Finished Show", 1, 1)
	allWatched.ViewCount = 1
	allWatched.LastViewedAt = 170

	items := []plex.MediaItem{movie, s4e1, s4e2, s4e3, special, other, other2, allWatched}

	got := ContinueWatching(items)
	// Die Hard 2 (in progress, stamp 200), Other Show S1E2 (in progress,
	// stamp 180), then West Wing S4E3 (next-up after S4E2, stamp 100).
	// Other Show's in-progress episode suppresses a duplicate next-up, and
	// a fully watched show has no next episode.
	if len(got) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(got))
	}
	if got[0].Title != "Die Hard 2" || got[1].Title != "Ep o2" || got[2].Title != "Ep w3" {
		t.Errorf("wrong entries/order: %q, %q, %q", got[0].Title, got[1].Title, got[2].Title)
	}
	if got[2] != &items[3] {
		t.Errorf("next-up should point into the source slice")
	}

	// With no watched episodes, there is nothing to inject.
	fresh := []plex.MediaItem{ep("f1", "Fresh", 1, 1), ep("f2", "Fresh", 1, 2)}
	if got := ContinueWatching(fresh); len(got) != 0 {
		t.Errorf("fresh show should have no entries: %+v", got)
	}
}

func TestContinueWatchingUsesMostRecentlyWatchedEpisode(t *testing.T) {
	ep := func(id string, season, n int64, watchedAt int64, watched bool) plex.MediaItem {
		it := plex.MediaItem{
			Key: "/local/metadata/" + id, Type: "episode", Title: "Ep " + id,
			ParentTitle: "The West Wing", ParentIndex: season, Index: n,
			Duration: 1000, LastViewedAt: watchedAt,
		}
		if watched {
			it.ViewCount = 1
		}
		return it
	}
	// A recent S4E2 watch followed by unwatched S4E3, while S5E5 is watched
	// long ago: next-up is S4E3 after the newest activity, not S5E6 after
	// the furthest watched episode.
	items := []plex.MediaItem{
		ep("w41", 4, 1, 0, false),
		ep("w42", 4, 2, 300, true),
		ep("w43", 4, 3, 0, false),
		ep("w55", 5, 5, 50, true),
		ep("w56", 5, 6, 0, false),
	}
	got := ContinueWatching(items)
	if len(got) != 1 || got[0].Title != "Ep w43" {
		t.Fatalf("expected S4E3 next-up, got %+v", got)
	}

	// Rewatching S4E2 after S4E3 was already watched skips to the first
	// unwatched episode after it, S4E4.
	items[2] = ep("w43", 4, 3, 40, true)
	items = append(items, ep("w44", 4, 4, 0, false))
	got = ContinueWatching(items)
	if len(got) != 1 || got[0].Title != "Ep w44" {
		t.Fatalf("expected first unwatched after S4E2 to be S4E4, got %+v", got)
	}
}

func TestInProgressBoundary(t *testing.T) {
	cases := []struct {
		offset, duration int
		want             bool
	}{
		{0, 1000, false},
		{1, 1000, false}, // <1% rounds to 0
		{10, 1000, true},
		{949, 1000, true},
		{950, 1000, false},
		{1000, 0, false},
	}
	for _, tc := range cases {
		it := plex.MediaItem{Duration: tc.duration, ViewOffset: tc.offset}
		if got := InProgress(&it); got != tc.want {
			t.Errorf("InProgress(offset=%d duration=%d) = %v, want %v", tc.offset, tc.duration, got, tc.want)
		}
	}
}

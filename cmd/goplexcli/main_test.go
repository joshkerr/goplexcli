package main

import (
	"testing"

	"github.com/joshkerr/goplexcli/internal/plex"
)

func TestBuildContinueWatching(t *testing.T) {
	media := []plex.MediaItem{
		{Title: "Watched", Duration: 1000, ViewOffset: 990, LastViewedAt: 100},      // >=95% -> excluded
		{Title: "InProgressOld", Duration: 1000, ViewOffset: 200, LastViewedAt: 50}, // included
		{Title: "NotStarted", Duration: 1000, ViewOffset: 0, LastViewedAt: 0},       // excluded
		{Title: "InProgressNew", Duration: 1000, ViewOffset: 300, LastViewedAt: 80}, // included
	}

	got := buildContinueWatching(media)

	if len(got) != 2 {
		t.Fatalf("expected 2 resumable items, got %d", len(got))
	}
	// Most recently viewed first.
	if got[0].Title != "InProgressNew" || got[1].Title != "InProgressOld" {
		t.Errorf("wrong order: got %q then %q", got[0].Title, got[1].Title)
	}

	// A watched episode brings the show's next-up episode into the hub.
	withShow := append(media,
		plex.MediaItem{Type: "episode", Title: "S4E2", ParentTitle: "The West Wing", ParentIndex: 4, Index: 2, Duration: 1000, ViewCount: 1, LastViewedAt: 60},
		plex.MediaItem{Type: "episode", Title: "S4E3", ParentTitle: "The West Wing", ParentIndex: 4, Index: 3, Duration: 1000},
	)
	got = buildContinueWatching(withShow)
	if len(got) != 3 || got[1].Title != "S4E3" {
		t.Errorf("expected next-up S4E3 between in-progress items, got %+v", got)
	}
}

func TestBuildRecentlyAdded(t *testing.T) {
	media := []plex.MediaItem{
		{Title: "Old", AddedAt: 10},
		{Title: "Newest", AddedAt: 30},
		{Title: "Mid", AddedAt: 20},
	}

	got := buildRecentlyAdded(media, 2)

	if len(got) != 2 {
		t.Fatalf("expected limit of 2, got %d", len(got))
	}
	if got[0].Title != "Newest" || got[1].Title != "Mid" {
		t.Errorf("wrong order/limit: got %q then %q", got[0].Title, got[1].Title)
	}

	// A zero limit means no cap.
	if all := buildRecentlyAdded(media, 0); len(all) != 3 {
		t.Errorf("zero limit should return all, got %d", len(all))
	}

	// The source slice must not be mutated.
	if media[0].Title != "Old" {
		t.Errorf("source slice was reordered")
	}
}

package cache

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/joshkerr/goplexcli/internal/plex"
)

func TestSQLiteIndexSyncAndFTS5Search(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "media.db")
	idx, err := OpenSQLiteIndex(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteIndex: %v", err)
	}
	defer idx.Close()

	c := &Cache{
		LastUpdated: time.Now(),
		Media: []plex.MediaItem{
			{
				Key:        "/library/metadata/1",
				ServerName: "Vault",
				Type:       "movie",
				Title:      "Dune: Part Two",
				Year:       2024,
				Director:   "Denis Villeneuve",
				Cast:       "Timothée Chalamet, Zendaya",
				Genre:      "Sci-Fi, Adventure",
				Summary:    "Paul Atreides unites with the Fremen on Arrakis.",
				AddedAt:    2000,
			},
			{
				Key:        "/library/metadata/2",
				ServerName: "Vault",
				Type:       "movie",
				Title:      "Arrival",
				Year:       2016,
				Director:   "Denis Villeneuve",
				Cast:       "Amy Adams, Jeremy Renner",
				Genre:      "Sci-Fi, Drama",
				Summary:    "A linguist communicates with alien visitors.",
				AddedAt:    1000,
			},
			{
				Key:         "/library/metadata/3",
				ServerName:  "Vault",
				Type:        "episode",
				Title:       "Anjin",
				ParentTitle: "Shōgun",
				ParentIndex: 1,
				Index:       1,
				AddedAt:     3000,
			},
		},
	}

	if err := idx.SyncFromCache(c); err != nil {
		t.Fatalf("SyncFromCache: %v", err)
	}
	n, err := idx.Count()
	if err != nil || n != 3 {
		t.Fatalf("Count = %d, err = %v; want 3", n, err)
	}

	// Prefix + diacritic-folded FTS5 search.
	hits, err := idx.SearchFTS("Shogun", 10)
	if err != nil {
		t.Fatalf("SearchFTS(Shogun): %v", err)
	}
	if len(hits) != 1 || hits[0].ParentTitle != "Shōgun" {
		t.Fatalf("SearchFTS(Shogun) = %+v, want Shōgun episode", hits)
	}

	// Director search via FTS5.
	hits, err = idx.SearchFTS("Villeneuve", 10)
	if err != nil {
		t.Fatalf("SearchFTS(Villeneuve): %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("SearchFTS(Villeneuve) = %d hits, want 2", len(hits))
	}

	// Indexed RecentMovies ordering.
	recent, err := idx.RecentMovies(10)
	if err != nil {
		t.Fatalf("RecentMovies: %v", err)
	}
	if len(recent) != 2 || recent[0].Title != "Dune: Part Two" {
		t.Fatalf("RecentMovies = %+v, want Dune: Part Two first", recent)
	}

	// Indexed EpisodesByShow lookup.
	eps, err := idx.EpisodesByShow("Shōgun")
	if err != nil || len(eps) != 1 || eps[0].Title != "Anjin" {
		t.Fatalf("EpisodesByShow = %+v, err = %v", eps, err)
	}
}

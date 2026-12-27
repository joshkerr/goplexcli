package main

import (
	"container/heap"
	"sort"
	"strings"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/plex"
)

// sortMovieItems returns the movie items matching opts' filters (genre,
// hide-foreign), ordered by opts.SortField / opts.Desc. An empty opts yields
// all movies sorted A-Z by title, matching the historical default.
func sortMovieItems(c *cache.Cache, opts BrowseOptions) []*plex.MediaItem {
	var items []*plex.MediaItem
	for i := range c.Media {
		if !opts.matchesMovie(&c.Media[i]) {
			continue
		}
		items = append(items, &c.Media[i])
	}
	sortMovies(items, opts)
	return items
}

// sortMovies orders movie items in place by opts.SortField / opts.Desc. Title
// is the tiebreaker for every field so equal values keep a stable, readable
// order. Lowercased titles are precomputed once (O(N)) instead of inside the
// O(N log N) comparator, which re-lowered both titles on every comparison.
func sortMovies(items []*plex.MediaItem, opts BrowseOptions) {
	type keyed struct {
		item  *plex.MediaItem
		lower string
	}
	keys := make([]keyed, len(items))
	for i, it := range items {
		keys[i] = keyed{item: it, lower: strings.ToLower(it.Title)}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i].item, keys[j].item
		switch opts.SortField {
		case "year":
			if a.Year != b.Year {
				return less(a.Year < b.Year, a.Year > b.Year, opts.Desc)
			}
		case "added":
			if a.AddedAt != b.AddedAt {
				return less(a.AddedAt < b.AddedAt, a.AddedAt > b.AddedAt, opts.Desc)
			}
		case "rating":
			if a.Rating != b.Rating {
				return less(a.Rating < b.Rating, a.Rating > b.Rating, opts.Desc)
			}
		case "duration":
			if a.Duration != b.Duration {
				return less(a.Duration < b.Duration, a.Duration > b.Duration, opts.Desc)
			}
		default: // "title" and unknown fields
			if keys[i].lower != keys[j].lower {
				return less(keys[i].lower < keys[j].lower, keys[i].lower > keys[j].lower, opts.Desc)
			}
		}
		return keys[i].lower < keys[j].lower
	})
	for i, k := range keys {
		items[i] = k.item
	}
}

// sortShowCards orders show cards in place by opts.SortField / opts.Desc.
// Cards carry only title/year plus the caller's added-order, so the supported
// fields are title, year, and added; anything else falls back to title. For
// "added" the incoming order (newest episode first, as produced by
// groupShowCards) is kept for desc and reversed for asc.
func sortShowCards(cards []MediaCardDTO, opts BrowseOptions) {
	switch opts.SortField {
	case "added":
		if !opts.Desc {
			for i, j := 0, len(cards)-1; i < j; i, j = i+1, j-1 {
				cards[i], cards[j] = cards[j], cards[i]
			}
		}
	default: // "title", "year", and fields shows don't carry (rating, duration)
		// Precompute lowercased titles once; the comparator only reads them.
		type keyed struct {
			card  MediaCardDTO
			lower string
		}
		keys := make([]keyed, len(cards))
		for i, c := range cards {
			keys[i] = keyed{card: c, lower: strings.ToLower(c.Title)}
		}
		sort.SliceStable(keys, func(i, j int) bool {
			if opts.SortField == "year" && keys[i].card.Year != keys[j].card.Year {
				return less(keys[i].card.Year < keys[j].card.Year, keys[i].card.Year > keys[j].card.Year, opts.Desc)
			}
			if keys[i].lower != keys[j].lower {
				return less(keys[i].lower < keys[j].lower, keys[i].lower > keys[j].lower, opts.Desc)
			}
			return false
		})
		for i, k := range keys {
			cards[i] = k.card
		}
	}
}

// less picks the ascending or descending comparison result based on desc.
func less(asc, desc, wantDesc bool) bool {
	if wantDesc {
		return desc
	}
	return asc
}

// newestItems returns up to limit items of mediaType matching keep (nil keeps
// all), newest first, using a bounded heap so a 20k-item library costs
// O(N log limit) instead of a full sort for a 60-card preview. A limit <= 0
// returns every matching item, newest first.
func newestItems(c *cache.Cache, mediaType string, limit int, keep func(*plex.MediaItem) bool) []*plex.MediaItem {
	if limit <= 0 {
		var items []*plex.MediaItem
		for i := range c.Media {
			if c.Media[i].Type == mediaType && (keep == nil || keep(&c.Media[i])) {
				items = append(items, &c.Media[i])
			}
		}
		sort.Slice(items, func(i, j int) bool { return items[i].AddedAt > items[j].AddedAt })
		return items
	}
	h := &addedAtHeap{}
	heap.Init(h)
	for i := range c.Media {
		m := &c.Media[i]
		if m.Type != mediaType || (keep != nil && !keep(m)) {
			continue
		}
		if h.Len() < limit {
			heap.Push(h, m)
		} else if m.AddedAt > (*h)[0].AddedAt {
			heap.Pop(h)
			heap.Push(h, m)
		}
	}
	items := make([]*plex.MediaItem, 0, h.Len())
	for h.Len() > 0 {
		items = append(items, heap.Pop(h).(*plex.MediaItem))
	}
	// Pop yields oldest-first; reverse to newest-first.
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return items
}

// addedAtHeap is a min-heap keyed on AddedAt, so the root is the oldest of the
// retained candidates and can be evicted when a newer item arrives.
type addedAtHeap []*plex.MediaItem

func (h addedAtHeap) Len() int           { return len(h) }
func (h addedAtHeap) Less(i, j int) bool { return h[i].AddedAt < h[j].AddedAt }
func (h addedAtHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *addedAtHeap) Push(x any)        { *h = append(*h, x.(*plex.MediaItem)) }
func (h *addedAtHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// recentlyAddedCards returns the newest items of a given type, newest first.
func recentlyAddedCards(a *App, c *cache.Cache, mediaType string, limit int) []MediaCardDTO {
	items := newestItems(c, mediaType, limit, nil)
	out := make([]MediaCardDTO, 0, len(items))
	for _, it := range items {
		out = append(out, a.toCard(it))
	}
	return out
}

// recentShowCards groups the `limit` newest episodes into one card per show,
// ordered by each show's newest episode. NewCount says how many of those
// recent episodes belong to the show; the card carries the synthetic
// "show:<title>" key so opening it lands in the show detail view.
func recentShowCards(a *App, c *cache.Cache, limit int) []MediaCardDTO {
	episodes := newestItems(c, "episode", limit, func(m *plex.MediaItem) bool { return m.ParentTitle != "" })

	order := []string{}
	byShow := map[string]*MediaCardDTO{}
	for _, ep := range episodes {
		card, ok := byShow[ep.ParentTitle]
		if !ok {
			card = &MediaCardDTO{
				Key:          "show:" + ep.ParentTitle,
				Type:         "show",
				Title:        ep.ParentTitle,
				DisplayTitle: ep.ParentTitle,
				Year:         ep.Year,
				ThumbURL:     a.showThumbURL(ep, 320, 480),
			}
			byShow[ep.ParentTitle] = card
			order = append(order, ep.ParentTitle)
		}
		card.NewCount++
	}

	out := make([]MediaCardDTO, 0, len(order))
	for _, name := range order {
		out = append(out, *byShow[name])
	}
	return out
}

// groupShowCards collapses cached episodes into one card per show, keyed by show
// title (ParentTitle). The first episode encountered supplies a poster. Shows are
// ordered by their most recently added episode, newest first.
func (a *App) groupShowCards(c *cache.Cache) []MediaCardDTO {
	return a.filteredShows(c, BrowseOptions{})
}

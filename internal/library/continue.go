package library

import (
	"sort"

	"github.com/joshkerr/goplexcli/internal/plex"
)

// InProgress reports whether an item has resumable progress: a positive
// offset that is at least 1% and less than 95% of the duration. It matches
// the desktop GUI's and browse API's Continue Watching test.
func InProgress(it *plex.MediaItem) bool {
	if it.ViewOffset <= 0 || it.Duration <= 0 {
		return false
	}
	pct := int(float64(it.ViewOffset) * 100 / float64(it.Duration))
	return pct > 0 && pct < 95
}

// ContinueWatching returns the entries for Continue Watching, newest activity
// first. It includes every in-progress movie or episode, plus the next-up
// episode for shows that have watched episodes but no in-progress episode
// (Plex's on-deck behavior). Shows with an in-progress episode already have
// their active entry, so no extra next-up is injected for them.
//
// Returned pointers refer into items.
func ContinueWatching(items []plex.MediaItem) []*plex.MediaItem {
	type entry struct {
		item  *plex.MediaItem
		stamp int64
	}

	var entries []entry
	episodesByShow := map[string][]*plex.MediaItem{}
	watchedStamp := map[string]int64{}
	showOrder := []string{}
	hasInProgressShow := map[string]bool{}

	for i := range items {
		it := &items[i]
		if InProgress(it) {
			entries = append(entries, entry{it, it.LastViewedAt})
			if it.Type == "episode" && it.ParentTitle != "" {
				hasInProgressShow[it.ParentTitle] = true
			}
		}
		if it.Type != "episode" || it.ParentTitle == "" {
			continue
		}
		if _, seen := episodesByShow[it.ParentTitle]; !seen {
			showOrder = append(showOrder, it.ParentTitle)
		}
		episodesByShow[it.ParentTitle] = append(episodesByShow[it.ParentTitle], it)
		if it.ViewCount > 0 {
			prev, ok := watchedStamp[it.ParentTitle]
			if !ok || it.LastViewedAt > prev {
				watchedStamp[it.ParentTitle] = it.LastViewedAt
			}
		}
	}

	for _, title := range showOrder {
		if hasInProgressShow[title] {
			continue
		}
		stamp, watched := watchedStamp[title]
		if !watched {
			continue
		}
		next := nextUnwatchedEpisode(episodesByShow[title])
		if next != nil {
			entries = append(entries, entry{next, stamp})
		}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].stamp > entries[j].stamp
	})

	out := make([]*plex.MediaItem, len(entries))
	for i := range entries {
		out[i] = entries[i].item
	}
	return out
}

// nextUnwatchedEpisode picks the next episode to watch after the most
// recently watched one in the show. Using the newest watched activity rather
// than the highest watched episode keeps a rewatch moving forward in the
// right season (watching S4E2 after an old S5E5 watch should offer S4E3, not
// S5E6). Watched episodes are skipped, and specials (season 0) are deferred
// like the show detail's next-up. It returns nil when there is no later
// unwatched episode.
func nextUnwatchedEpisode(episodes []*plex.MediaItem) *plex.MediaItem {
	eps := append([]*plex.MediaItem(nil), episodes...)
	sort.SliceStable(eps, func(i, j int) bool {
		a, b := eps[i], eps[j]
		if a.ParentIndex != b.ParentIndex {
			if (a.ParentIndex == 0) != (b.ParentIndex == 0) {
				return b.ParentIndex == 0
			}
			return a.ParentIndex < b.ParentIndex
		}
		if a.Index != b.Index {
			return a.Index < b.Index
		}
		return a.Title < b.Title
	})
	latest := -1
	for i, ep := range eps {
		if ep.ViewCount <= 0 {
			continue
		}
		if latest < 0 || ep.LastViewedAt >= eps[latest].LastViewedAt {
			latest = i
		}
	}
	if latest < 0 {
		return nil
	}
	for i := latest + 1; i < len(eps); i++ {
		if eps[i].ViewCount > 0 {
			continue
		}
		if eps[i].ParentIndex != 0 || len(eps) == 1 {
			return eps[i]
		}
	}
	return nil
}

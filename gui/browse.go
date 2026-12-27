package main

import (
	"sort"
	"strings"
	"time"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/plex"
)

// Filter choices come from indexed items, including local and offline sources.
type BrowseChoices struct {
	Servers   []string `json:"servers"`
	Languages []string `json:"languages"`
	Years     []int    `json:"years"`
}

func (a *App) BrowseChoices() BrowseChoices {
	c := a.media()
	out := BrowseChoices{Servers: []string{}, Languages: []string{}, Years: []int{}}
	if c == nil {
		return out
	}
	servers, languages, years := map[string]bool{}, map[string]bool{}, map[int]bool{}
	for i := range c.Media {
		m := &c.Media[i]
		if m.ServerName != "" {
			servers[m.ServerName] = true
		}
		if m.Year > 0 {
			years[m.Year] = true
		}
		for _, tag := range strings.Split(m.AudioLanguages, ",") {
			if tag = strings.TrimSpace(tag); tag != "" {
				languages[tag] = true
			}
		}
	}
	for s := range servers {
		out.Servers = append(out.Servers, s)
	}
	for l := range languages {
		out.Languages = append(out.Languages, l)
	}
	for y := range years {
		out.Years = append(out.Years, y)
	}
	sort.Strings(out.Servers)
	sort.Strings(out.Languages)
	sort.Sort(sort.Reverse(sort.IntSlice(out.Years)))
	return out
}

func (o BrowseOptions) matchesSource(m *plex.MediaItem) bool {
	return (o.Server == "" || m.ServerName == o.Server) && (o.AddedDays <= 0 || m.AddedAt >= time.Now().Unix()-int64(o.AddedDays)*86400)
}

func watchState(m *plex.MediaItem) string {
	if isInProgress(m) {
		return "progress"
	}
	if m.ViewCount > 0 || progressPct(m) >= 95 {
		return "watched"
	}
	return "unwatched"
}

func (o BrowseOptions) matchesMovie(m *plex.MediaItem) bool {
	return m.Type == "movie" && o.matchesSource(m) &&
		(o.Watch == "" || watchState(m) == o.Watch) &&
		(o.Genre == "" || hasTag(m.Genre, o.Genre)) &&
		(o.Year == 0 || m.Year == o.Year) && m.Rating >= o.MinRating &&
		(o.Language == "" || hasTag(m.AudioLanguages, o.Language)) &&
		(!o.HideForeign || !m.IsForeignLanguage())
}

// Group before filtering to preserve episode counts, show identity and the
// order of equal-scoring search hits. Only materialize art for returned cards.
type showSummary struct {
	first            *plex.MediaItem
	count, watched   int
	playing, matches bool
	latest           int64
}

func groupTitles(c *cache.Cache, opts BrowseOptions) []showSummary {
	byTitle := make(map[string]int)
	var groups []showSummary
	for i := range c.Media {
		m := &c.Media[i]
		if m.Type != "episode" || m.ParentTitle == "" {
			continue
		}
		n, ok := byTitle[m.ParentTitle]
		if !ok {
			n = len(groups)
			byTitle[m.ParentTitle] = n
			groups = append(groups, showSummary{first: m})
		}
		g := &groups[n]
		g.count++
		g.latest = max(g.latest, m.AddedAt)
		g.matches = g.matches || opts.matchesSource(m)
		if opts.Watch != "" {
			switch watchState(m) {
			case "progress":
				g.playing = true
			case "watched":
				g.watched++
			}
		}
	}
	sortShowSummaries(groups)
	return groups
}

// groupTitlesWithIndex builds show summaries directly from the cached
// mediaIndex (skipping movie rows and avoiding repeated hash-map growth).
func groupTitlesWithIndex(c *cache.Cache, idx *mediaIndex, opts BrowseOptions) []showSummary {
	if idx == nil {
		return groupTitles(c, opts)
	}
	groups := make([]showSummary, 0, len(idx.showOrder))
	for _, title := range idx.showOrder {
		epIndices := idx.episodesByShow[title]
		if len(epIndices) == 0 {
			continue
		}
		g := showSummary{
			first: &c.Media[epIndices[0]],
			count: len(epIndices),
		}
		for _, ei := range epIndices {
			m := &c.Media[ei]
			g.latest = max(g.latest, m.AddedAt)
			g.matches = g.matches || opts.matchesSource(m)
			if opts.Watch != "" {
				switch watchState(m) {
				case "progress":
					g.playing = true
				case "watched":
					g.watched++
				}
			}
		}
		groups = append(groups, g)
	}
	sortShowSummaries(groups)
	return groups
}

func sortShowSummaries(groups []showSummary) {
	// Precompute lowercased titles once instead of inside the comparator.
	lower := make([]string, len(groups))
	for i := range groups {
		lower[i] = strings.ToLower(groups[i].first.ParentTitle)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].latest != groups[j].latest {
			return groups[i].latest > groups[j].latest
		}
		return lower[i] < lower[j]
	})
}

func (g showSummary) card(a *App) MediaCardDTO {
	m := g.first
	return MediaCardDTO{Key: "show:" + m.ParentTitle, Type: "show", Title: m.ParentTitle, DisplayTitle: m.ParentTitle, Year: m.Year, ThumbURL: a.showThumbURL(m, 320, 480), EpisodeCount: g.count}
}

func (a *App) filteredShows(c *cache.Cache, opts BrowseOptions) []MediaCardDTO {
	groups := groupTitlesWithIndex(c, a.mediaIndexFor(c), opts)
	cards := make([]MediaCardDTO, 0, len(groups))
	for _, g := range groups {
		if !g.matches || (opts.Year != 0 && g.first.Year != opts.Year) {
			continue
		}
		state := "unwatched"
		if g.playing || (g.watched > 0 && g.watched < g.count) {
			state = "progress"
		} else if g.watched == g.count {
			state = "watched"
		}
		if opts.Watch == "" || opts.Watch == state {
			cards = append(cards, g.card(a))
		}
	}
	return cards
}

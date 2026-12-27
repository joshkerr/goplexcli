package main

import (
	"container/heap"
	"fmt"
	"sort"
	"strings"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/library"
	"github.com/joshkerr/goplexcli/internal/libserver"
	"github.com/joshkerr/goplexcli/internal/plex"
	"github.com/sahilm/fuzzy"
)

// MediaDTO is the frontend-facing shape of a media item (or a synthetic "show"
// row). For real items Key is the Plex metadata key; for grouped shows it is
// "show:<title>".
type MediaDTO struct {
	Key            string  `json:"key"`
	Type           string  `json:"type"` // movie | show | episode
	Title          string  `json:"title"`
	DisplayTitle   string  `json:"displayTitle"`
	Year           int     `json:"year"`
	Summary        string  `json:"summary"`
	Tagline        string  `json:"tagline,omitempty"`
	Rating         float64 `json:"rating"`
	AudienceRating float64 `json:"audienceRating,omitempty"`
	Duration       int     `json:"duration"`
	ContentRating  string  `json:"contentRating"`
	Studio         string  `json:"studio"`
	Director       string  `json:"director"`
	Genre          string  `json:"genre"`
	Cast           string  `json:"cast"`
	ParentTitle    string  `json:"parentTitle"` // show name (episodes)
	GrandTitle     string  `json:"grandTitle"`  // season name (episodes)
	Index          int64   `json:"index"`       // episode number
	ParentIndex    int64   `json:"parentIndex"` // season number
	ViewOffset     int     `json:"viewOffset"`
	ViewCount      int     `json:"viewCount"`
	ProgressPct    int     `json:"progressPct"`
	ThumbURL       string  `json:"thumbURL"`
	ArtURL         string  `json:"artURL"`                 // widescreen background art for the detail panel; "" when none
	ClearLogoURL   string  `json:"clearLogoURL,omitempty"` // transparent title logo when provided by Plex; "" when none
	Aired          string  `json:"aired"`                  // release / original air date ("2021-07-23"); "" when unknown
	ServerName     string  `json:"serverName"`
	EpisodeCount   int     `json:"episodeCount"` // for show rows
	Size           int64   `json:"size"`         // file size in bytes; a show's is its episodes' total; 0 when unknown
}

// MediaCardDTO is the lightweight shape sent to the poster grid. It omits the
// heavy text fields (summary, cast, genre, director) so a 20k-item library
// serializes to a manageable payload; full details are fetched per-item via
// GetItem when a card is opened.
type MediaCardDTO struct {
	Key          string `json:"key"`
	Type         string `json:"type"`
	Title        string `json:"title"`
	Year         int    `json:"year"`
	DisplayTitle string `json:"displayTitle"`
	ThumbURL     string `json:"thumbURL"`
	ProgressPct  int    `json:"progressPct"`
	ViewCount    int    `json:"viewCount"`
	EpisodeCount int    `json:"episodeCount"`
	NewCount     int    `json:"newCount"` // recently added episodes; set only by recentShowCards
}

// PersonDTO is one actor/director suggestion for the search bar's People row.
type PersonDTO struct {
	Name  string `json:"name"`
	Role  string `json:"role"`  // "director" | "actor"
	Count int    `json:"count"` // number of movies with this tag
}

// SeasonDTO describes one season of a show for the drill-down view.
type SeasonDTO struct {
	Season       int `json:"season"`
	EpisodeCount int `json:"episodeCount"`
}

// media returns the parsed media cache, memoized in memory. The first call (or
// the first after an invalidation) reads and decodes media.json; subsequent
// calls reuse the parsed copy. Returns nil if the cache can't be loaded.
func (a *App) media() *cache.Cache {
	a.mediaMu.RLock()
	c := a.mediaCache
	a.mediaMu.RUnlock()
	if c != nil {
		return c
	}

	loaded, err := cache.Load()
	if err != nil {
		return nil
	}
	a.mediaMu.Lock()
	a.mediaCache = loaded
	a.mediaMu.Unlock()
	return loaded
}

// setMedia replaces the in-memory media cache (used after a reindex so the new
// library is served without re-reading disk) and records an incremental diff
// for /cache/delta when replacing an older cache.
func (a *App) setMedia(c *cache.Cache) {
	a.mediaMu.Lock()
	prev := a.mediaCache
	a.mediaCache = c
	a.mediaMu.Unlock()
	if a.lan != nil && prev != nil && c != nil && prev != c {
		go a.lan.DeltaLog().RecordDiff(prev, c)
	}
	a.invalidateHeroCache()
	a.refreshLibraryServer()
}

// mediaIndex is a read-only keyed view over one cache.Cache generation.
// Indices point into c.Media; the index is rebuilt when the cache pointer
// changes (the same invalidation signal similarIndex uses), so playback
// mutations to items in place stay visible through it.
type mediaIndex struct {
	byKey          map[string]int
	byItemID       map[string]int // ServerName+Key -> index (matches iOS MediaItem.id)
	movies         []int          // cache-order indices of movie items
	showOrder      []string       // distinct show ParentTitle in first-seen cache order
	episodesByShow map[string][]int // cache-order indices of episodes per ParentTitle
}

func (a *App) mediaIndexFor(c *cache.Cache) *mediaIndex {
	a.idxMu.Lock()
	defer a.idxMu.Unlock()
	if a.mediaIdx != nil && a.idxBuiltFrom == c {
		return a.mediaIdx
	}
	idx := &mediaIndex{
		byKey:          make(map[string]int, len(c.Media)),
		byItemID:       make(map[string]int, len(c.Media)),
		episodesByShow: make(map[string][]int),
	}
	for i := range c.Media {
		m := &c.Media[i]
		if m.Key != "" {
			if _, dup := idx.byKey[m.Key]; !dup {
				idx.byKey[m.Key] = i
			}
			itemID := m.ServerName + m.Key
			if _, dup := idx.byItemID[itemID]; !dup {
				idx.byItemID[itemID] = i
			}
		}
		if m.Type == "movie" {
			idx.movies = append(idx.movies, i)
		} else if m.Type == "episode" && m.ParentTitle != "" {
			if _, seen := idx.episodesByShow[m.ParentTitle]; !seen {
				idx.showOrder = append(idx.showOrder, m.ParentTitle)
			}
			idx.episodesByShow[m.ParentTitle] = append(idx.episodesByShow[m.ParentTitle], i)
		}
	}
	a.mediaIdx = idx
	a.idxBuiltFrom = c
	return idx
}

// invalidateMedia drops the in-memory copy so the next access reloads from disk.
func (a *App) invalidateMedia() {
	a.mediaMu.Lock()
	a.mediaCache = nil
	a.mediaMu.Unlock()
	a.invalidateHeroCache()
}

// thumbURL registers a token-free, same-origin URL backed by the persistent
// poster cache. Plex produces a rendition sized for its display context.
func (a *App) thumbURL(item *plex.MediaItem, width, height int) string {
	if item.Thumb == "" {
		return ""
	}
	base := item.ServerURL
	if base == "" {
		return ""
	}
	cfg := a.config()
	return a.posters.register(posterSource{
		ServerURL:   strings.TrimRight(base, "/"),
		FallbackURL: cfg.FallbackURLFor(base, item.ServerName, libserver.IsLocalKey(item.Key)),
		ThumbPath:   item.Thumb,
		Token:       cfg.TokenForURL(base),
		Width:       width,
		Height:      height,
	})
}

// artURL registers the item's widescreen background art (Plex "art", or
// the TMDB backdrop of a locally indexed title) at a size for the detail
// panel's hero band; "" when the item has none (a library indexed before
// art was captured).
func (a *App) artURL(item *plex.MediaItem) string {
	if item.Art == "" || item.ServerURL == "" {
		return ""
	}
	base := strings.TrimRight(item.ServerURL, "/")
	cfg := a.config()
	return a.posters.register(posterSource{
		ServerURL:   base,
		FallbackURL: cfg.FallbackURLFor(base, item.ServerName, libserver.IsLocalKey(item.Key)),
		ThumbPath:   item.Art,
		Token:       cfg.TokenForURL(base),
		Width:       1280,
		Height:      720,
	})
}

// showThumbURL builds a poster URL for a show card derived from one of its
// episodes. It prefers the show poster (the episode's grandparentThumb) over the
// episode still (Thumb), which is only a screenshot from that episode. Older
// caches indexed before grandparentThumb was captured fall back to the still.
func (a *App) showThumbURL(episode *plex.MediaItem, width, height int) string {
	if episode.GrandparentThumb == "" {
		return a.thumbURL(episode, width, height)
	}
	base := episode.ServerURL
	if base == "" {
		return ""
	}
	cfg := a.config()
	return a.posters.register(posterSource{
		ServerURL:   strings.TrimRight(base, "/"),
		FallbackURL: cfg.FallbackURLFor(base, episode.ServerName, libserver.IsLocalKey(episode.Key)),
		ThumbPath:   episode.GrandparentThumb,
		Token:       cfg.TokenForURL(base),
		Width:       width,
		Height:      height,
	})
}

// clearLogoURL registers a transparent Plex clearLogo asset for serving
// through the loopback poster cache (keeping Plex tokens out of the browser
// and preserving PNG alpha transparency).
func (a *App) clearLogoURL(serverURL, logoPath string) string {
	if logoPath == "" {
		return ""
	}
	if strings.HasPrefix(logoPath, "http://") || strings.HasPrefix(logoPath, "https://") {
		return a.posters.register(posterSource{
			ThumbPath: logoPath,
			Raw:       true,
		})
	}
	if serverURL == "" {
		return ""
	}
	base := strings.TrimRight(serverURL, "/")
	cfg := a.config()
	return a.posters.register(posterSource{
		ServerURL:   base,
		FallbackURL: cfg.FallbackURLFor(base, "", strings.HasPrefix(logoPath, "/local/")),
		ThumbPath:   logoPath,
		Token:       cfg.TokenForURL(base),
		Raw:         true,
	})
}

// toDTO converts a cached MediaItem into its frontend shape.
func (a *App) toDTO(item *plex.MediaItem) MediaDTO {
	return MediaDTO{
		Key:            item.Key,
		Type:           item.Type,
		Title:          item.Title,
		DisplayTitle:   item.FormatMediaTitle(),
		Year:           item.Year,
		Summary:        item.Summary,
		Tagline:        item.Tagline,
		Rating:         item.Rating,
		AudienceRating: item.AudienceRating,
		Duration:       item.Duration,
		ContentRating:  item.ContentRating,
		Studio:         item.Studio,
		Director:       item.Director,
		Genre:          item.Genre,
		Cast:           item.Cast,
		ParentTitle:    item.ParentTitle,
		GrandTitle:     item.GrandTitle,
		Index:          item.Index,
		ParentIndex:    item.ParentIndex,
		ViewOffset:     item.ViewOffset,
		ViewCount:      item.ViewCount,
		ProgressPct:    progressPct(item),
		ThumbURL:       a.thumbURL(item, 500, 750),
		ArtURL:         a.artURL(item),
		ClearLogoURL:   a.clearLogoURL(item.ServerURL, item.ClearLogo),
		Aired:          item.OriginallyAired,
		ServerName:     item.ServerName,
		Size:           item.Size,
	}
}

// toCard converts a cached MediaItem into the lightweight grid shape. Episode
// cards (e.g. "New Episodes") use the show poster rather than the episode still,
// which is a 16:9 screenshot that is often missing and doesn't suit the tall
// poster grid.
func (a *App) toCard(item *plex.MediaItem) MediaCardDTO {
	thumb := a.thumbURL(item, 320, 480)
	if item.Type == "episode" {
		thumb = a.showThumbURL(item, 320, 480)
	}
	return MediaCardDTO{
		Key:          item.Key,
		Type:         item.Type,
		Title:        item.Title,
		Year:         item.Year,
		DisplayTitle: item.FormatMediaTitle(),
		ThumbURL:     thumb,
		ProgressPct:  progressPct(item),
		ViewCount:    item.ViewCount,
	}
}

// progressPct returns the watched percentage (0-100) for an item, matching the
// logic in plex.FormatMediaTitle.
func progressPct(item *plex.MediaItem) int {
	if item.Duration <= 0 || item.ViewOffset <= 0 {
		return 0
	}
	return int(float64(item.ViewOffset) * 100 / float64(item.Duration))
}

// isInProgress reports whether an item belongs in "Continue Watching": it has a
// resume position and is less than 95% complete.
func isInProgress(item *plex.MediaItem) bool {
	pct := progressPct(item)
	return item.ViewOffset > 0 && pct > 0 && pct < 95
}

// BrowseOptions carries the filters and sort order the frontend applies to
// the movie, TV, and favorites grids; the fixed-order categories (recently
// added, continue watching) ignore it. An empty value (Genre "", SortField "")
// yields each category's historical default.
type BrowseOptions struct {
	Watch       string  `json:"watch"`
	Server      string  `json:"server"`
	AddedDays   int     `json:"addedDays"`
	Year        int     `json:"year"`
	MinRating   float64 `json:"minRating"`
	Language    string  `json:"language"`
	Genre       string  `json:"genre"`     // "" = all genres
	SortField   string  `json:"sortField"` // title | year | added | rating | duration
	Desc        bool    `json:"desc"`
	HideForeign bool    `json:"hideForeign"` // drop non-English-language movies
}

// ListCategory returns the poster-grid rows for a sidebar category as
// lightweight cards, read from the in-memory cache. opts (genre filter + sort)
// is honored for the "movies", "tv-shows", and favorites categories; the
// recently-added and continue-watching categories keep their fixed ordering.
//
//	movies                  — all movies, filtered/sorted per opts (default A-Z)
//	tv-shows                — distinct shows (grouped from episodes), sorted
//	                          per opts (default: newest episode first)
//	recently-added-movies   — newest movies by AddedAt
//	recently-added-tv       — shows with the newest episodes, one card per show
//	continue-watching       — in-progress items, most recently viewed first
//	favorites-movies        — favorited movies, filtered/sorted per opts
//	favorites-tv            — favorited shows, sorted per opts (no genre filter)
func (a *App) ListCategory(category string, opts BrowseOptions) []MediaCardDTO {
	c := a.media()
	if c == nil {
		return []MediaCardDTO{}
	}

	switch category {
	case "movies":
		items := sortMovieItems(c, opts)
		out := make([]MediaCardDTO, 0, len(items))
		for _, it := range items {
			out = append(out, a.toCard(it))
		}
		return a.warmedCards(out)

	case "tv-shows":
		cards := a.filteredShows(c, opts)
		// An empty SortField keeps the historical newest-episode-first order;
		// sortShowCards would otherwise interpret it as title A-Z.
		if opts.SortField != "" {
			sortShowCards(cards, opts)
		}
		return a.warmedCards(cards)

	case "favorites-movies":
		fav := a.favSnapshot()
		var items []*plex.MediaItem
		for i := range c.Media {
			m := &c.Media[i]
			if !fav[m.Key] || !opts.matchesMovie(m) {
				continue
			}
			items = append(items, m)
		}
		sortMovies(items, opts)
		out := make([]MediaCardDTO, 0, len(items))
		for _, it := range items {
			out = append(out, a.toCard(it))
		}
		return a.warmedCards(out)

	case "favorites-tv":
		fav := a.favSnapshot()
		all := a.filteredShows(c, opts) // ordered by latest added episode, newest first
		cards := make([]MediaCardDTO, 0, len(all))
		for _, card := range all {
			if fav[card.Key] {
				cards = append(cards, card)
			}
		}
		sortShowCards(cards, opts)
		return a.warmedCards(cards)

	case "recently-added-movies":
		return a.warmedCards(recentlyAddedCards(a, c, "movie", 60))

	case "recently-added-tv":
		return a.warmedCards(recentShowCards(a, c, 60))

	case "continue-watching":
		items := library.ContinueWatching(c.Media)
		out := make([]MediaCardDTO, 0, len(items))
		for _, it := range items {
			out = append(out, a.toCard(it))
		}
		return a.warmedCards(out)
	}

	return []MediaCardDTO{}
}

// GetItem returns the full details for a single card key, fetched on demand
// when a card is opened. The key may be a real Plex metadata key or a synthetic
// "show:<title>" key produced by show grouping.
func (a *App) GetItem(key string) (MediaDTO, error) {
	c := a.media()
	if c == nil {
		return MediaDTO{}, fmt.Errorf("media cache is empty")
	}

	if title, ok := strings.CutPrefix(key, "show:"); ok {
		return a.showDTO(c, title)
	}

	if i, ok := a.mediaIndexFor(c).byKey[key]; ok {
		return a.toDTO(&c.Media[i]), nil
	}
	return MediaDTO{}, fmt.Errorf("item not found")
}

// showDTO builds a full show detail row by aggregating its episodes (summary,
// genre and poster come from the first episode; the count from all of them).
func (a *App) showDTO(c *cache.Cache, title string) (MediaDTO, error) {
	dto := MediaDTO{Key: "show:" + title, Type: "show", Title: title, DisplayTitle: title}
	found := false
	for _, i := range a.mediaIndexFor(c).episodesByShow[title] {
		item := &c.Media[i]
		if !found {
			dto.Year = item.Year
			dto.Summary = item.Summary
			dto.Tagline = item.Tagline
			dto.Rating = item.Rating
			dto.AudienceRating = item.AudienceRating
			dto.Genre = item.Genre
			// Show-level facts ride on every episode (Plex and the local
			// index both stamp them there).
			dto.ContentRating = item.ContentRating
			dto.Studio = item.Studio
			dto.Director = item.Director
			dto.Cast = item.Cast
			dto.ThumbURL = a.showThumbURL(item, 500, 750)
			dto.ArtURL = a.artURL(item)
			dto.ClearLogoURL = a.clearLogoURL(item.ServerURL, item.ClearLogo)
			dto.ServerName = item.ServerName
			found = true
		}
		dto.EpisodeCount++
		dto.Size += item.Size
	}
	if !found {
		return MediaDTO{}, fmt.Errorf("show not found")
	}
	return dto, nil
}

// movieGenreLimit caps how many genres the movie genre filter offers. The
// library's genre tags have a long tail (niche tags like "News" or "Short"); we
// surface only the most common ones, which map to Plex's primary genres.
const movieGenreLimit = 12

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

// hasTag reports whether a comma-separated tag field ("Romance, Comedy" or
// "Tom Hardy, Cillian Murphy") contains want, compared case-insensitively as a
// whole token. Used for the genre filter and for field-scoped searches over the
// director/cast/genre fields.
func hasTag(field, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	for _, g := range strings.Split(field, ",") {
		if strings.ToLower(strings.TrimSpace(g)) == want {
			return true
		}
	}
	return false
}

// MovieGenres returns the most common movie genres (up to movieGenreLimit),
// most frequent first, for the genre filter dropdown. Ties are broken
// alphabetically so the list is stable across calls.
func (a *App) MovieGenres() []string {
	c := a.media()
	if c == nil {
		return []string{}
	}
	counts := map[string]int{}
	for i := range c.Media {
		if c.Media[i].Type != "movie" {
			continue
		}
		for _, g := range strings.Split(c.Media[i].Genre, ",") {
			g = strings.TrimSpace(g)
			if g != "" {
				counts[g]++
			}
		}
	}
	genres := make([]string, 0, len(counts))
	for g := range counts {
		genres = append(genres, g)
	}
	sort.Slice(genres, func(i, j int) bool {
		if counts[genres[i]] != counts[genres[j]] {
			return counts[genres[i]] > counts[genres[j]]
		}
		return genres[i] < genres[j]
	})
	if len(genres) > movieGenreLimit {
		genres = genres[:movieGenreLimit]
	}
	return genres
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

// GetSeasons returns the seasons available for a show, ascending.
func (a *App) GetSeasons(showTitle string) []SeasonDTO {
	c := a.media()
	if c == nil {
		return []SeasonDTO{}
	}
	counts := map[int]int{}
	for _, i := range a.mediaIndexFor(c).episodesByShow[showTitle] {
		counts[int(c.Media[i].ParentIndex)]++
	}
	out := make([]SeasonDTO, 0, len(counts))
	for season, n := range counts {
		out = append(out, SeasonDTO{Season: season, EpisodeCount: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Season < out[j].Season })
	return out
}

// GetEpisodes returns the episodes of a show's season, in episode order. A
// season holds at most a few dozen items, so it returns full DTOs (the episode
// list in the detail modal needs titles, durations and progress).
func (a *App) GetEpisodes(showTitle string, season int) []MediaDTO {
	c := a.media()
	if c == nil {
		return []MediaDTO{}
	}
	var items []*plex.MediaItem
	for _, i := range a.mediaIndexFor(c).episodesByShow[showTitle] {
		if int(c.Media[i].ParentIndex) == season {
			items = append(items, &c.Media[i])
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Index < items[j].Index })
	out := make([]MediaDTO, 0, len(items))
	for _, it := range items {
		out = append(out, a.toDTO(it))
	}
	if out == nil {
		return []MediaDTO{}
	}
	return out
}

// searchLimit caps the number of results returned for a query. With a
// virtualized grid the frontend can render more, but capping keeps results
// relevant and the payload small.
const searchLimit = 200

// searchFields are the movie fields a field-scoped query can filter on. The
// prefix (e.g. "director") maps to the MediaItem field it reads.
var searchFields = map[string]func(*plex.MediaItem) string{
	"director": func(m *plex.MediaItem) string { return m.Director },
	"cast":     func(m *plex.MediaItem) string { return m.Cast },
	"genre":    func(m *plex.MediaItem) string { return m.Genre },
}

// parseFieldQuery recognizes a field-scoped query of the form `field:value` or
// `field:"value"` where field is one of searchFields (case-insensitive). It's
// what a director/cast/genre click in the detail modal produces. Plain queries
// (including titles that merely contain a colon, e.g. "Aliens: Special
// Edition") return ok=false and fall through to the normal fuzzy title search.
func parseFieldQuery(query string) (field, value string, ok bool) {
	i := strings.IndexByte(query, ':')
	if i <= 0 {
		return "", "", false
	}
	field = strings.ToLower(query[:i])
	if _, known := searchFields[field]; !known {
		return "", "", false
	}
	value = strings.TrimSpace(strings.Trim(strings.TrimSpace(query[i+1:]), `"`))
	if value == "" {
		return "", "", false
	}
	return field, value, true
}

// filterMoviesByField returns the movies whose field (director/cast/genre)
// contains value as a whole comma-separated token, sorted A-Z by title and
// capped at searchLimit.
func (a *App) filterMoviesByField(c *cache.Cache, field, value string) []MediaCardDTO {
	get := searchFields[field]
	var items []*plex.MediaItem
	for i := range c.Media {
		if c.Media[i].Type != "movie" {
			continue
		}
		if hasTag(get(&c.Media[i]), value) {
			items = append(items, &c.Media[i])
		}
	}
	type keyed struct {
		item  *plex.MediaItem
		lower string
	}
	keys := make([]keyed, len(items))
	for i, it := range items {
		keys[i] = keyed{item: it, lower: strings.ToLower(it.Title)}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].lower < keys[j].lower })
	for i, k := range keys {
		items[i] = k.item
	}
	if len(items) > searchLimit {
		items = items[:searchLimit]
	}
	out := make([]MediaCardDTO, 0, len(items))
	for _, it := range items {
		out = append(out, a.toCard(it))
	}
	a.warmCards(out)
	return nonNilCards(out)
}

// Search fuzzy-matches the query against movie titles and show names, returning
// lightweight cards (capped at searchLimit). An empty query returns nothing. A
// field-scoped query (e.g. `director:"Christopher Nolan"`, produced by clicking
// a name in the detail modal) instead filters movies by that exact tag.
func (a *App) Search(query string) []MediaCardDTO {
	query = strings.TrimSpace(query)
	if query == "" {
		return []MediaCardDTO{}
	}
	c := a.media()
	if c == nil {
		return []MediaCardDTO{}
	}

	if field, value, ok := parseFieldQuery(query); ok {
		return a.filterMoviesByField(c, field, value)
	}

	// Rank titles first using the cached mediaIndex so Search skips scanning
	// 300k+ episode rows.
	idx := a.mediaIndexFor(c)
	groups := groupTitlesWithIndex(c, idx, BrowseOptions{})
	titles := make([]string, 0, len(idx.movies)+len(groups))
	for _, mi := range idx.movies {
		titles = append(titles, c.Media[mi].Title)
	}
	for _, g := range groups {
		titles = append(titles, g.first.ParentTitle)
	}
	matches := fuzzy.Find(query, titles)
	out := make([]MediaCardDTO, 0, min(len(matches), searchLimit))
	for _, m := range matches {
		if m.Index < len(idx.movies) {
			out = append(out, a.toCard(&c.Media[idx.movies[m.Index]]))
		} else {
			out = append(out, groups[m.Index-len(idx.movies)].card(a))
		}
		if len(out) >= searchLimit {
			break
		}
	}
	a.warmCards(out)
	return nonNilCards(out)
}

// searchPeopleLimit caps the People suggestion row in the search bar.
const searchPeopleLimit = 8

// SearchPeople returns actor/director suggestions whose names contain the
// query (case-insensitive, 2+ characters) for the search bar's People row.
// Prefix matches rank first, then higher movie counts. Movies only — the same
// scope the cast:/director: field filters cover.
func (a *App) SearchPeople(query string) []PersonDTO {
	query = strings.ToLower(strings.TrimSpace(query))
	if len(query) < 2 {
		return []PersonDTO{}
	}
	c := a.media()
	if c == nil {
		return []PersonDTO{}
	}

	// Dedupe case-insensitively per role; the first spelling seen wins.
	type personKey struct{ role, lower string }
	seen := map[personKey]*PersonDTO{}
	add := func(role, name string) {
		name = strings.TrimSpace(name)
		lower := strings.ToLower(name)
		if name == "" || !strings.Contains(lower, query) {
			return
		}
		k := personKey{role, lower}
		if p := seen[k]; p != nil {
			p.Count++
			return
		}
		seen[k] = &PersonDTO{Name: name, Role: role, Count: 1}
	}
	for i := range c.Media {
		m := &c.Media[i]
		if m.Type != "movie" {
			continue
		}
		for _, name := range strings.Split(m.Director, ",") {
			add("director", name)
		}
		for _, name := range strings.Split(m.Cast, ",") {
			add("actor", name)
		}
	}

	type keyedPerson struct {
		person PersonDTO
		lower  string
		prefix bool
	}
	out := make([]keyedPerson, 0, len(seen))
	for _, p := range seen {
		lower := strings.ToLower(p.Name)
		out = append(out, keyedPerson{person: *p, lower: lower, prefix: strings.HasPrefix(lower, query)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].prefix != out[j].prefix {
			return out[i].prefix
		}
		if out[i].person.Count != out[j].person.Count {
			return out[i].person.Count > out[j].person.Count
		}
		return out[i].lower < out[j].lower
	})
	people := make([]PersonDTO, len(out))
	for i, k := range out {
		people[i] = k.person
	}
	if len(people) > searchPeopleLimit {
		people = people[:searchPeopleLimit]
	}
	return people
}

// nonNilCards guarantees a non-nil slice so the frontend always receives a JSON
// array, never null.
func nonNilCards(in []MediaCardDTO) []MediaCardDTO {
	if in == nil {
		return []MediaCardDTO{}
	}
	return in
}

// Warm a small first screen. PosterGrid requests the actual window and
// nearby rows after scrolling settles, including the chosen zoom rendition.
const warmPosterCount = 12

func (a *App) warmedCards(cards []MediaCardDTO) []MediaCardDTO {
	a.warmCards(cards)
	return nonNilCards(cards)
}

// WarmPosters pre-fetches the given poster URLs into the disk cache off the UI
// thread. The frontend calls it as the visible grid window settles (notably
// after a far jump-scroll) so the backend transcodes that window in parallel on
// its own connection pool — independent of the browser's ~6-connections-per-
// origin cap — turning the browser's subsequent image requests into fast file
// serves. Already-cached posters are skipped cheaply (a stat). Returns
// immediately; warming continues in the background.
func (a *App) WarmPosters(urls []string) {
	if a.posters == nil || len(urls) == 0 {
		return
	}
	go a.posters.warm(urls)
}

// warmCards kicks off a background warm of the first posters in a result set so
// they're cached before the browser requests them. It's a no-op once the
// posters are already on disk (the warmer stats before fetching).
func (a *App) warmCards(cards []MediaCardDTO) {
	if a.posters == nil {
		return
	}
	urls := make([]string, 0, warmPosterCount)
	for i := range cards {
		if len(urls) >= warmPosterCount {
			break
		}
		if cards[i].ThumbURL != "" {
			urls = append(urls, cards[i].ThumbURL)
		}
	}
	if len(urls) > 0 {
		go a.posters.warmAll(urls)
	}
}

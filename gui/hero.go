package main

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/library"
	"github.com/joshkerr/goplexcli/internal/libserver"
	"github.com/joshkerr/goplexcli/internal/plex"
	"github.com/joshkerr/goplexcli/internal/tmdb"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const heroSpotlightLimit = 5

// HeroSlideDTO is the immediately-available (cache-backed) payload for one
// slide in the top-of-page Hero Showcase on Continue, Movies, and TV Shows.
type HeroSlideDTO struct {
	Key            string   `json:"key"`
	Type           string   `json:"type"` // movie | show | episode
	Title          string   `json:"title"`
	Subtitle       string   `json:"subtitle"`
	Year           int      `json:"year"`
	Summary        string   `json:"summary"`
	Tagline        string   `json:"tagline"`
	Rating         float64  `json:"rating"`
	AudienceRating float64  `json:"audienceRating"`
	Duration       int      `json:"duration"` // milliseconds
	ContentRating  string   `json:"contentRating"`
	Studio         string   `json:"studio"`
	Director       string   `json:"director"`
	Genre          string   `json:"genre"`
	Cast           string   `json:"cast"`
	ServerName     string   `json:"serverName"`
	AddedAt        int64    `json:"addedAt"`
	LastViewedAt   int64    `json:"lastViewedAt"`
	ViewOffset     int      `json:"viewOffset"`
	ViewCount      int      `json:"viewCount"`
	ProgressPct    int      `json:"progressPct"`
	InProgress     bool     `json:"inProgress"`
	Season         int      `json:"season"`
	Episode        int      `json:"episode"`
	SeasonCount    int      `json:"seasonCount"`
	EpisodeCount   int      `json:"episodeCount"`
	UnwatchedCount int      `json:"unwatchedCount"`
	ThumbURL       string   `json:"thumbURL"`
	ArtURL         string   `json:"artURL"`
	ClearLogoURL   string   `json:"clearLogoURL"`
	PlayKeys       []string `json:"playKeys"`
	PlayResume     bool     `json:"playResume"`
	PlayLabel      string   `json:"playLabel"`
	DetailsKey     string   `json:"detailsKey"`
}

// HeroEnrichmentDTO is the asynchronously-fetched TMDB and/or live Plex
// enrichment for one featured Hero Showcase slide (transparent logo, textless
// backdrop, portrait poster, tagline, overview, ratings, credits, trailer).
type HeroEnrichmentDTO struct {
	Title          string   `json:"title,omitempty"`
	LogoURL        string   `json:"logoURL,omitempty"`
	BackdropURL    string   `json:"backdropURL,omitempty"`
	PosterURL      string   `json:"posterURL,omitempty"`
	Tagline        string   `json:"tagline,omitempty"`
	Overview       string   `json:"overview,omitempty"`
	Rating         float64  `json:"rating,omitempty"`
	AudienceRating float64  `json:"audienceRating,omitempty"`
	Certification  string   `json:"certification,omitempty"`
	Runtime        int      `json:"runtime,omitempty"` // minutes
	Year           int      `json:"year,omitempty"`
	EndYear        int      `json:"endYear,omitempty"`
	Status         string   `json:"status,omitempty"`
	Genres         []string `json:"genres,omitempty"`
	Networks       []string `json:"networks,omitempty"`
	Directors      []string `json:"directors,omitempty"`
	Creators       []string `json:"creators,omitempty"`
	Cast           []string `json:"cast,omitempty"`
	TrailerKey     string   `json:"trailerKey,omitempty"`
}

func (a *App) invalidateHeroCache() {
	a.heroMu.Lock()
	a.heroCache = make(map[string]HeroEnrichmentDTO)
	a.heroMu.Unlock()
}

// GetHeroSlides returns up to 5 featured titles for the Hero Showcase on
// "continue-watching", "movies", or "tv-shows", reading purely from the
// in-memory media cache so the billboard paints instantaneously.
func (a *App) GetHeroSlides(category string) []HeroSlideDTO {
	c := a.media()
	if c == nil {
		return []HeroSlideDTO{}
	}

	var slides []HeroSlideDTO
	switch category {
	case "continue-watching":
		slides = a.continueHeroSlides(c)
	case "movies":
		slides = a.movieHeroSlides(c)
	case "tv-shows":
		slides = a.showHeroSlides(c)
	default:
		return []HeroSlideDTO{}
	}

	// Warm hero posters and backdrops on the background pool so they arrive
	// immediately from the loopback cache.
	warmURLs := make([]string, 0, len(slides)*3)
	for _, s := range slides {
		if s.ArtURL != "" {
			warmURLs = append(warmURLs, s.ArtURL)
		}
		if s.ThumbURL != "" {
			warmURLs = append(warmURLs, s.ThumbURL)
		}
		if s.ClearLogoURL != "" {
			warmURLs = append(warmURLs, s.ClearLogoURL)
		}
	}
	if len(warmURLs) > 0 {
		go a.posters.warm(warmURLs)
	}
	return slides
}

func (a *App) continueHeroSlides(c *cache.Cache) []HeroSlideDTO {
	items := library.ContinueWatching(c.Media)
	if len(items) > heroSpotlightLimit {
		items = items[:heroSpotlightLimit]
	}
	out := make([]HeroSlideDTO, 0, len(items))
	for _, it := range items {
		inProg := isInProgress(it)
		isEp := it.Type == "episode"
		title := it.Title
		subtitle := ""
		thumb := a.thumbURL(it, 500, 750)
		playLabel := "Resume"
		if isEp {
			if it.ParentTitle != "" {
				title = it.ParentTitle
				subtitle = it.Title
			}
			thumb = a.showThumbURL(it, 500, 750)
			if !inProg {
				playLabel = episodePlayLabel(int(it.ParentIndex), int(it.Index), false)
			}
		} else if !inProg {
			playLabel = "Play"
		}
		out = append(out, HeroSlideDTO{
			Key:            it.Key,
			Type:           it.Type,
			Title:          title,
			Subtitle:       subtitle,
			Year:           it.Year,
			Summary:        it.Summary,
			Tagline:        it.Tagline,
			Rating:         it.Rating,
			AudienceRating: it.AudienceRating,
			Duration:       it.Duration,
			ContentRating:  it.ContentRating,
			Studio:         it.Studio,
			Director:       it.Director,
			Genre:          it.Genre,
			Cast:           it.Cast,
			ServerName:     it.ServerName,
			AddedAt:        it.AddedAt,
			LastViewedAt:   it.LastViewedAt,
			ViewOffset:     it.ViewOffset,
			ViewCount:      it.ViewCount,
			ProgressPct:    progressPct(it),
			InProgress:     inProg,
			Season:         int(it.ParentIndex),
			Episode:        int(it.Index),
			ThumbURL:       thumb,
			ArtURL:         a.artURL(it),
			ClearLogoURL:   a.clearLogoURL(it.ServerURL, it.ClearLogo),
			PlayKeys:       []string{it.Key},
			PlayResume:     inProg,
			PlayLabel:      playLabel,
			DetailsKey:     it.Key,
		})
	}
	return out
}

func (a *App) movieHeroSlides(c *cache.Cache) []HeroSlideDTO {
	var movies []*plex.MediaItem
	for i := range c.Media {
		if c.Media[i].Type == "movie" {
			movies = append(movies, &c.Media[i])
		}
	}
	if len(movies) == 0 {
		return []HeroSlideDTO{}
	}
	sort.Slice(movies, func(i, j int) bool {
		if movies[i].AddedAt != movies[j].AddedAt {
			return movies[i].AddedAt > movies[j].AddedAt
		}
		return strings.ToLower(movies[i].Title) < strings.ToLower(movies[j].Title)
	})
	var unwatched, watched []*plex.MediaItem
	for _, m := range movies {
		if watchState(m) == "watched" {
			watched = append(watched, m)
		} else {
			unwatched = append(unwatched, m)
		}
	}
	picked := append(unwatched, watched...)
	if len(picked) > heroSpotlightLimit {
		picked = picked[:heroSpotlightLimit]
	}

	out := make([]HeroSlideDTO, 0, len(picked))
	for _, m := range picked {
		inProg := isInProgress(m)
		isWatched := watchState(m) == "watched"
		playLabel := "Play now"
		if inProg {
			playLabel = "Resume"
		} else if isWatched {
			playLabel = "Watch again"
		}
		out = append(out, HeroSlideDTO{
			Key:            m.Key,
			Type:           "movie",
			Title:          m.Title,
			Year:           m.Year,
			Summary:        m.Summary,
			Tagline:        m.Tagline,
			Rating:         m.Rating,
			AudienceRating: m.AudienceRating,
			Duration:       m.Duration,
			ContentRating:  m.ContentRating,
			Studio:         m.Studio,
			Director:       m.Director,
			Genre:          m.Genre,
			Cast:           m.Cast,
			ServerName:     m.ServerName,
			AddedAt:        m.AddedAt,
			LastViewedAt:   m.LastViewedAt,
			ViewOffset:     m.ViewOffset,
			ViewCount:      m.ViewCount,
			ProgressPct:    progressPct(m),
			InProgress:     inProg,
			ThumbURL:       a.thumbURL(m, 500, 750),
			ArtURL:         a.artURL(m),
			ClearLogoURL:   a.clearLogoURL(m.ServerURL, m.ClearLogo),
			PlayKeys:       []string{m.Key},
			PlayResume:     inProg,
			PlayLabel:      playLabel,
			DetailsKey:     m.Key,
		})
	}
	return out
}

type showHeroGroup struct {
	title     string
	first     *plex.MediaItem
	episodes  []*plex.MediaItem
	seasons   map[int]struct{}
	latest    int64
	unwatched int
	minYear   int
}

func (a *App) showHeroSlides(c *cache.Cache) []HeroSlideDTO {
	byTitle := make(map[string]*showHeroGroup)
	var groups []*showHeroGroup
	for i := range c.Media {
		m := &c.Media[i]
		if m.Type != "episode" || m.ParentTitle == "" {
			continue
		}
		g := byTitle[m.ParentTitle]
		if g == nil {
			g = &showHeroGroup{
				title:   m.ParentTitle,
				first:   m,
				seasons: make(map[int]struct{}),
			}
			byTitle[m.ParentTitle] = g
			groups = append(groups, g)
		}
		g.episodes = append(g.episodes, m)
		if m.ParentIndex > 0 {
			g.seasons[int(m.ParentIndex)] = struct{}{}
		}
		if m.AddedAt > g.latest {
			g.latest = m.AddedAt
		}
		if watchState(m) != "watched" {
			g.unwatched++
		}
		if m.Year > 0 && (g.minYear == 0 || m.Year < g.minYear) {
			g.minYear = m.Year
		}
	}
	if len(groups) == 0 {
		return []HeroSlideDTO{}
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].latest != groups[j].latest {
			return groups[i].latest > groups[j].latest
		}
		return strings.ToLower(groups[i].title) < strings.ToLower(groups[j].title)
	})

	var withUnwatched, finished []*showHeroGroup
	for _, g := range groups {
		if g.unwatched > 0 {
			withUnwatched = append(withUnwatched, g)
		} else {
			finished = append(finished, g)
		}
	}
	picked := append(withUnwatched, finished...)
	if len(picked) > heroSpotlightLimit {
		picked = picked[:heroSpotlightLimit]
	}

	out := make([]HeroSlideDTO, 0, len(picked))
	for _, g := range picked {
		rep := g.first
		// Prefer an episode that carries art/clearLogo/summary if the first one lacks it.
		for _, ep := range g.episodes {
			if rep.Art == "" && ep.Art != "" {
				rep = ep
				break
			}
		}
		playKeys, playResume, playLabel, nextEp := pickShowNextPlay(g.episodes)
		seasonCount := len(g.seasons)
		if seasonCount == 0 && len(g.episodes) > 0 {
			seasonCount = 1
		}
		year := g.minYear
		if year == 0 {
			year = rep.Year
		}
		seasonNum, epNum := 0, 0
		if nextEp != nil {
			seasonNum = int(nextEp.ParentIndex)
			epNum = int(nextEp.Index)
		}
		out = append(out, HeroSlideDTO{
			Key:            "show:" + g.title,
			Type:           "show",
			Title:          g.title,
			Year:           year,
			Summary:        rep.Summary,
			Tagline:        rep.Tagline,
			Rating:         rep.Rating,
			AudienceRating: rep.AudienceRating,
			Duration:       rep.Duration,
			ContentRating:  rep.ContentRating,
			Studio:         rep.Studio,
			Director:       rep.Director,
			Genre:          rep.Genre,
			Cast:           rep.Cast,
			ServerName:     rep.ServerName,
			AddedAt:        g.latest,
			Season:         seasonNum,
			Episode:        epNum,
			SeasonCount:    seasonCount,
			EpisodeCount:   len(g.episodes),
			UnwatchedCount: g.unwatched,
			ThumbURL:       a.showThumbURL(rep, 500, 750),
			ArtURL:         a.artURL(rep),
			ClearLogoURL:   a.clearLogoURL(rep.ServerURL, rep.ClearLogo),
			PlayKeys:       playKeys,
			PlayResume:     playResume,
			PlayLabel:      playLabel,
			DetailsKey:     "show:" + g.title,
		})
	}
	return out
}

// pickShowNextPlay chooses the best episode(s) to play from a show's Hero CTA:
//  1. Most recently viewed in-progress episode (resume=true, single key so mpv seeks)
//  2. Next unwatched episode after the most recently watched one (queues rest of season)
//  3. First unwatched episode in regular-season order (queues rest of season)
//  4. First episode overall ("Play again", queues season) when every episode is watched
func pickShowNextPlay(episodes []*plex.MediaItem) (keys []string, resume bool, label string, target *plex.MediaItem) {
	if len(episodes) == 0 {
		return nil, false, "Play", nil
	}
	eps := append([]*plex.MediaItem(nil), episodes...)
	sort.SliceStable(eps, func(i, j int) bool {
		a, b := eps[i], eps[j]
		if a.ParentIndex != b.ParentIndex {
			if (a.ParentIndex == 0) != (b.ParentIndex == 0) {
				return b.ParentIndex == 0 // defer Specials (season 0)
			}
			return a.ParentIndex < b.ParentIndex
		}
		if a.Index != b.Index {
			return a.Index < b.Index
		}
		return a.Title < b.Title
	})

	// 1. Most recently viewed in-progress episode.
	var inProg *plex.MediaItem
	for _, ep := range eps {
		if !isInProgress(ep) {
			continue
		}
		if inProg == nil || ep.LastViewedAt >= inProg.LastViewedAt {
			inProg = ep
		}
	}
	if inProg != nil {
		return []string{inProg.Key}, true, episodePlayLabel(int(inProg.ParentIndex), int(inProg.Index), true), inProg
	}

	seasonQueue := func(startIdx int) []string {
		season := eps[startIdx].ParentIndex
		var q []string
		for i := startIdx; i < len(eps); i++ {
			if eps[i].ParentIndex != season {
				break
			}
			q = append(q, eps[i].Key)
		}
		return q
	}

	// 2. Next unwatched episode after the most recently watched one.
	latestWatched := -1
	for i, ep := range eps {
		if ep.ViewCount <= 0 {
			continue
		}
		if latestWatched < 0 || ep.LastViewedAt >= eps[latestWatched].LastViewedAt {
			latestWatched = i
		}
	}
	if latestWatched >= 0 {
		for i := latestWatched + 1; i < len(eps); i++ {
			if eps[i].ViewCount > 0 {
				continue
			}
			if eps[i].ParentIndex != 0 || len(eps) == 1 {
				return seasonQueue(i), false, episodePlayLabel(int(eps[i].ParentIndex), int(eps[i].Index), false), eps[i]
			}
		}
	}

	// 3. First unwatched episode overall.
	for i, ep := range eps {
		if watchState(ep) != "watched" {
			return seasonQueue(i), false, episodePlayLabel(int(ep.ParentIndex), int(ep.Index), false), ep
		}
	}

	// 4. All episodes watched — offer Play again from the beginning.
	return seasonQueue(0), false, "Play again", eps[0]
}

func episodePlayLabel(season, ep int, resume bool) string {
	verb := "Play"
	if resume {
		verb = "Resume"
	}
	if season > 0 && ep > 0 {
		return fmt.Sprintf("%s S%02dE%02d", verb, season, ep)
	}
	if ep > 0 {
		return fmt.Sprintf("%s E%02d", verb, ep)
	}
	return verb
}

// GetHeroEnrichment fetches rich metadata (transparent logo, textless
// backdrop, theatrical poster, tagline, overview, ratings, credits, trailer)
// for a single Hero Showcase slide from Plex live metadata and/or TMDB (when
// a TMDB API key is configured). Results are cached in memory per session and
// TMDB responses are disk-cached for 30 days.
func (a *App) GetHeroEnrichment(key string) HeroEnrichmentDTO {
	key = strings.TrimSpace(key)
	if key == "" {
		return HeroEnrichmentDTO{}
	}

	a.heroMu.RLock()
	if cached, ok := a.heroCache[key]; ok {
		a.heroMu.RUnlock()
		return cached
	}
	a.heroMu.RUnlock()

	val, _, _ := a.heroGroup.Do(key, func() (any, error) {
		a.heroMu.RLock()
		if cached, ok := a.heroCache[key]; ok {
			a.heroMu.RUnlock()
			return cached, nil
		}
		a.heroMu.RUnlock()

		enriched := a.computeHeroEnrichment(key)
		a.heroMu.Lock()
		a.heroCache[key] = enriched
		a.heroMu.Unlock()
		return enriched, nil
	})
	if dto, ok := val.(HeroEnrichmentDTO); ok {
		return dto
	}
	return HeroEnrichmentDTO{}
}

func (a *App) computeHeroEnrichment(key string) HeroEnrichmentDTO {
	c := a.media()
	if c == nil {
		return HeroEnrichmentDTO{}
	}

	var (
		item      *plex.MediaItem
		kind      string // "movie" | "tv"
		queryName string
		queryYear int
		isShowKey bool
	)

	if showTitle, ok := strings.CutPrefix(key, "show:"); ok {
		isShowKey = true
		kind = "tv"
		queryName = showTitle
		for i := range c.Media {
			m := &c.Media[i]
			if m.Type == "episode" && m.ParentTitle == showTitle {
				if item == nil {
					item = m
				}
				if m.Year > 0 && (queryYear == 0 || m.Year < queryYear) {
					queryYear = m.Year
				}
			}
		}
	} else {
		for i := range c.Media {
			if c.Media[i].Key == key {
				item = &c.Media[i]
				break
			}
		}
		if item != nil {
			if item.Type == "episode" {
				kind = "tv"
				queryName = item.ParentTitle
				if queryName == "" {
					queryName = item.Title
				}
				for i := range c.Media {
					m := &c.Media[i]
					if m.Type == "episode" && m.ParentTitle == queryName && m.Year > 0 {
						if queryYear == 0 || m.Year < queryYear {
							queryYear = m.Year
						}
					}
				}
			} else {
				kind = "movie"
				queryName = item.Title
				queryYear = item.Year
			}
		}
	}

	if item == nil || queryName == "" {
		return HeroEnrichmentDTO{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	cfg := a.config()
	var out HeroEnrichmentDTO

	// 1. Live Plex metadata (for Plex-backed items): picks up show-level
	// synopsis/tagline/rating/audienceRating/clearLogo/art/cast even when no
	// TMDB key is configured or the cache predates those fields. Tries primary
	// and configured fallback server URLs so remote sessions succeed quickly.
	if !libserver.IsLocalKey(item.Key) && item.ServerURL != "" {
		candidates := cfg.CandidateURLsFor(item.ServerURL, item.ServerName, false)
		fallbackBase := cfg.FallbackURLFor(item.ServerURL, item.ServerName, false)
		followGrandparent := kind == "tv"
		var detail *plex.ItemDetail
		var activeBase string
		var activeToken string
		for i, base := range candidates {
			token := cfg.TokenForURL(base)
			client, err := plex.NewWithName(base, token, item.ServerName)
			if err != nil {
				continue
			}
			attemptCtx := ctx
			var attemptCancel context.CancelFunc
			if i == 0 && len(candidates) > 1 {
				attemptCtx, attemptCancel = context.WithTimeout(ctx, 3*time.Second)
			}
			d, err := client.GetMetadataDetail(attemptCtx, item.Key, followGrandparent)
			if attemptCancel != nil {
				attemptCancel()
			}
			if err == nil && d != nil {
				detail = d
				activeBase = base
				activeToken = token
				break
			}
		}
		if detail != nil {
			out.Title = detail.Title
			out.Tagline = detail.Tagline
			out.Overview = detail.Summary
			out.Rating = detail.Rating
			out.AudienceRating = detail.AudienceRating
			out.Certification = detail.ContentRating
			if detail.Duration > 0 {
				out.Runtime = (detail.Duration + 30000) / 60000
			}
			out.Year = detail.Year
			out.Genres = detail.Genres
			out.Directors = detail.Directors
			out.Cast = detail.Cast
			if detail.Studio != "" {
				out.Networks = []string{detail.Studio}
			}
			if detail.ClearLogo != "" {
				out.LogoURL = a.clearLogoURL(activeBase, detail.ClearLogo)
			}
			if detail.Art != "" {
				out.BackdropURL = a.posters.register(posterSource{
					ServerURL:   activeBase,
					FallbackURL: fallbackBase,
					ThumbPath:   detail.Art,
					Token:       activeToken,
					Width:       1280,
					Height:      720,
				})
			}
			if detail.Thumb != "" && (isShowKey || kind == "movie") {
				out.PosterURL = a.posters.register(posterSource{
					ServerURL:   activeBase,
					FallbackURL: fallbackBase,
					ThumbPath:   detail.Thumb,
					Token:       activeToken,
					Width:       500,
					Height:      750,
				})
			}
		}
	}

	// 2. TMDB enrichment (when a TMDB key is configured): supplies transparent
	// PNG title logos, textless w1280 backdrops, w500 theatrical posters,
	// taglines, TMDB acclaim, creators/directors, cast, and YouTube trailers.
	if strings.TrimSpace(cfg.TMDBAPIKey) != "" {
		if meta := a.fetchTMDBHero(ctx, cfg, kind, queryName, queryYear); meta != nil {
			mergeTMDBHero(&out, meta)
		}
	}

	return out
}

var newHeroTMDBClient = library.NewTMDBClient

func (a *App) fetchTMDBHero(ctx context.Context, cfg *config.Config, kind, title string, year int) *tmdb.HeroMeta {
	cacheDir, err := config.GetCacheDir()
	if err != nil {
		return nil
	}
	client, err := newHeroTMDBClient(cfg, cacheDir)
	if err != nil || client == nil {
		return nil
	}
	if kind == "tv" {
		id, err := client.SearchTV(ctx, title, year)
		if err != nil || id <= 0 {
			return nil
		}
		meta, err := client.HeroTV(ctx, id)
		if err != nil {
			return nil
		}
		return meta
	}
	id, err := client.SearchMovie(ctx, title, year)
	if err != nil || id <= 0 {
		return nil
	}
	meta, err := client.HeroMovie(ctx, id)
	if err != nil {
		return nil
	}
	return meta
}

func mergeTMDBHero(out *HeroEnrichmentDTO, m *tmdb.HeroMeta) {
	if m == nil {
		return
	}
	if m.Title != "" {
		out.Title = m.Title
	}
	if m.LogoPath != "" {
		out.LogoURL = tmdb.ImageURL(m.LogoPath, "w500")
	}
	if m.BackdropPath != "" {
		out.BackdropURL = tmdb.ImageURL(m.BackdropPath, "w1280")
	}
	if m.PosterPath != "" {
		out.PosterURL = tmdb.ImageURL(m.PosterPath, "w500")
	}
	if m.Tagline != "" {
		out.Tagline = m.Tagline
	}
	if m.Overview != "" {
		out.Overview = m.Overview
	}
	if m.VoteAverage > 0 {
		out.Rating = m.VoteAverage
	}
	if m.Certification != "" {
		out.Certification = m.Certification
	}
	if m.Runtime > 0 {
		out.Runtime = m.Runtime
	}
	if m.Year > 0 {
		out.Year = m.Year
	}
	if m.EndYear > 0 {
		out.EndYear = m.EndYear
	}
	if m.Status != "" {
		out.Status = m.Status
	}
	if len(m.Genres) > 0 {
		out.Genres = m.Genres
	}
	if len(m.Networks) > 0 {
		out.Networks = m.Networks
	} else if len(out.Networks) == 0 && len(m.Studios) > 0 {
		out.Networks = m.Studios[:1]
	}
	if len(m.Directors) > 0 {
		out.Directors = m.Directors
	}
	if len(m.Creators) > 0 {
		out.Creators = m.Creators
	}
	if len(m.Cast) > 0 {
		out.Cast = m.Cast
	}
	if m.TrailerKey != "" {
		out.TrailerKey = m.TrailerKey
	}
}

// OpenExternalURL opens a safe external HTTPS URL (such as a YouTube trailer)
// in the user's default web browser.
func (a *App) OpenExternalURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return fmt.Errorf("only https URLs can be opened externally")
	}
	if a.ctx == nil {
		return fmt.Errorf("window not ready")
	}
	wruntime.BrowserOpenURL(a.ctx, u.String())
	return nil
}

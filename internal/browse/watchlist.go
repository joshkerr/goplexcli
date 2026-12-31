package browse

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/joshkerr/goplexcli/internal/plex"
)

// WatchlistEntry is a movie entry supplied by a companion watchlist (e.g. Lumen).
type WatchlistEntry struct {
	Title  string `json:"title"`
	Year   string `json:"year"`
	TMDBID int    `json:"tmdbId,omitempty"`
	Date   string `json:"date,omitempty"`
}

func (ix *Index) movieTitleMap() map[string][]*plex.MediaItem {
	ix.moviesByTitleOnce.Do(func() {
		m := make(map[string][]*plex.MediaItem, len(ix.movies))
		for _, it := range ix.movies {
			k := normalizeWatchlistLoose(it.Title)
			if k != "" {
				m[k] = append(m[k], it)
			}
			if it.OriginalTitle != "" {
				ok := normalizeWatchlistLoose(it.OriginalTitle)
				if ok != "" && ok != k {
					m[ok] = append(m[ok], it)
				}
			}
		}
		ix.moviesByTitle = m
	})
	return ix.moviesByTitle
}

// MatchWatchlist resolves external movie watchlist entries against the movies
// in the index, returning cards for those that exist in the library while
// preserving the watchlist's order.
func (ix *Index) MatchWatchlist(entries []WatchlistEntry, fav map[string]bool) []Card {
	out := []Card{}
	if len(entries) == 0 || len(ix.movies) == 0 {
		return out
	}
	byTitle := ix.movieTitleMap()
	seen := make(map[string]bool, len(entries))

	for _, entry := range entries {
		loose := normalizeWatchlistLoose(entry.Title)
		if loose == "" {
			continue
		}
		cands := byTitle[loose]
		if len(cands) == 0 {
			continue
		}
		best := pickBestWatchlistMatch(cands, entry, ix.local)
		if best == nil || seen[best.Key] {
			continue
		}
		seen[best.Key] = true
		out = append(out, ix.card(best, fav))
	}
	return out
}

func pickBestWatchlistMatch(cands []*plex.MediaItem, entry WatchlistEntry, isLocal func(*plex.MediaItem) bool) *plex.MediaItem {
	wlYear := parseWatchlistYear(entry.Year)
	wlExact := normalizeWatchlistSpaces(entry.Title)

	var best *plex.MediaItem
	bestScore := -1
	for _, cand := range cands {
		score := 0
		if wlYear > 0 {
			if cand.Year > 0 {
				diff := cand.Year - wlYear
				if diff < 0 {
					diff = -diff
				}
				if diff > 1 {
					continue
				}
				if diff == 0 {
					score += 100
				} else {
					score += 50
				}
			} else {
				score += 10
			}
		}
		if normalizeWatchlistSpaces(cand.Title) == wlExact ||
			(cand.OriginalTitle != "" && normalizeWatchlistSpaces(cand.OriginalTitle) == wlExact) {
			score += 20
		}
		if isLocal != nil && isLocal(cand) {
			score += 10
		}
		if best == nil || score > bestScore || (score == bestScore && cand.Size > best.Size) ||
			(score == bestScore && cand.Size == best.Size && cand.Year > best.Year) {
			best = cand
			bestScore = score
		}
	}
	return best
}

func parseWatchlistYear(raw string) int {
	raw = strings.TrimSpace(raw)
	if len(raw) < 4 {
		return 0
	}
	for i := 0; i+4 <= len(raw); i++ {
		sub := raw[i : i+4]
		y, err := strconv.Atoi(sub)
		if err == nil && y >= 1880 && y <= 2100 {
			return y
		}
	}
	return 0
}

// normalizeWatchlistSpaces folds case and collapses any Unicode whitespace
// (including non-breaking spaces such as \u00a0 from Letterboxd) into single
// ASCII spaces.
func normalizeWatchlistSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
	return strings.TrimSpace(b.String())
}

// normalizeWatchlistLoose strips punctuation and normalizes "&" to "and" so
// minor formatting differences between Letterboxd/Lumen and TMDB still match.
func normalizeWatchlistLoose(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := true
	for _, r := range strings.ToLower(s) {
		if r == '&' {
			if !inSpace {
				b.WriteByte(' ')
			}
			b.WriteString("and ")
			inSpace = true
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			inSpace = false
			continue
		}
		if !inSpace {
			b.WriteByte(' ')
			inSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

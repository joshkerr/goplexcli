package main

import (
	"sort"
	"strings"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/plex"
	"github.com/sahilm/fuzzy"
)

// searchLimit caps the number of results returned for a query. With a
// virtualized grid the frontend can render more, but capping keeps results
// relevant and the payload small.
const searchLimit = 200

// searchPeopleLimit caps the People suggestion row in the search bar.
const searchPeopleLimit = 8

// searchFields are the movie fields a field-scoped query can filter on. The
// prefix (e.g. "director") maps to the MediaItem field it reads.
var searchFields = map[string]func(*plex.MediaItem) string{
	"director": func(m *plex.MediaItem) string { return m.Director },
	"cast":     func(m *plex.MediaItem) string { return m.Cast },
	"genre":    func(m *plex.MediaItem) string { return m.Genre },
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
	idx := a.mediaIndexFor(c)
	var items []*plex.MediaItem
	for _, mi := range idx.movies {
		if hasTag(get(&c.Media[mi]), value) {
			items = append(items, &c.Media[mi])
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

	idx := a.mediaIndexFor(c)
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
	for _, mi := range idx.movies {
		m := &c.Media[mi]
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

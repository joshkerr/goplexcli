package lansync

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/plex"
)

const (
	maxDeltaEntries    = 24
	maxDeltaItemsTotal = 5000
	deltaMaxRatio      = 0.20
)

// ItemID returns the stable cross-device identifier for a MediaItem, matching
// iOS MediaItem.id ("ServerName" + "Key").
func ItemID(m plex.MediaItem) string {
	return m.ServerName + m.Key
}

// DeltaEntry records the exact diff between two consecutive cache states.
type DeltaEntry struct {
	From     time.Time        `json:"from"`
	To       time.Time        `json:"to"`
	Upserted []plex.MediaItem `json:"upserted,omitempty"`
	Removed  []string         `json:"removed,omitempty"`
}

// DeltaResponse is returned by GET /cache/delta?since=<rfc3339>.
// When Full is true the caller should fall back to pulling the full /cache.
type DeltaResponse struct {
	Full        bool             `json:"full"`
	LastUpdated time.Time        `json:"lastUpdated"`
	Count       int              `json:"count"`
	Upserted    []plex.MediaItem `json:"upserted,omitempty"`
	Removed     []string         `json:"removed,omitempty"`
}

// DeltaLog stores a bounded ring of recent cache diffs in memory and on disk
// so peers can pull KB-sized incremental updates via GET /cache/delta.
type DeltaLog struct {
	mu      sync.RWMutex
	entries []DeltaEntry
}

// NewDeltaLog creates a DeltaLog, loading any previously persisted entries.
func NewDeltaLog() *DeltaLog {
	d := &DeltaLog{}
	d.load()
	return d
}

func deltaLogPath() (string, error) {
	dir, err := config.GetCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "delta_log.json"), nil
}

func (d *DeltaLog) load() {
	path, err := deltaLogPath()
	if err != nil {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var entries []DeltaEntry
	if json.Unmarshal(data, &entries) == nil {
		d.entries = entries
	}
}

func (d *DeltaLog) saveLocked() {
	path, err := deltaLogPath()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return
	}
	data, err := json.Marshal(d.entries)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".delta-*.json.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Rename(tmpPath, path)
}

// RecordDiff computes and appends the diff from prev to next. If either cache
// is nil or the diff exceeds maxDeltaItemsTotal, the log is cleared so clients
// cleanly fall back to a full sync instead of replaying stale history.
func (d *DeltaLog) RecordDiff(prev, next *cache.Cache) {
	if next == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if prev == nil || prev.LastUpdated.IsZero() {
		d.entries = nil
		d.saveLocked()
		return
	}

	prevByID := make(map[string]plex.MediaItem, len(prev.Media))
	for _, it := range prev.Media {
		prevByID[ItemID(it)] = it
	}

	var upserted []plex.MediaItem
	seenNext := make(map[string]struct{}, len(next.Media))
	for _, it := range next.Media {
		id := ItemID(it)
		seenNext[id] = struct{}{}
		old, existed := prevByID[id]
		if !existed || old != it {
			upserted = append(upserted, it)
		}
	}

	var removed []string
	for id := range prevByID {
		if _, ok := seenNext[id]; !ok {
			removed = append(removed, id)
		}
	}

	if len(upserted)+len(removed) > maxDeltaItemsTotal {
		d.entries = nil
		d.saveLocked()
		return
	}

	entry := DeltaEntry{
		From:     prev.LastUpdated,
		To:       next.LastUpdated,
		Upserted: upserted,
		Removed:  removed,
	}
	d.entries = append(d.entries, entry)
	if len(d.entries) > maxDeltaEntries {
		d.entries = d.entries[len(d.entries)-maxDeltaEntries:]
	}
	d.saveLocked()
}

// Since builds a consolidated DeltaResponse for a peer whose cache timestamp is
// `since`, given the current cache metadata (lastUpdated, count).
func (d *DeltaLog) Since(since time.Time, currentLastUpdated time.Time, currentCount int) DeltaResponse {
	if !currentLastUpdated.After(since) {
		return DeltaResponse{
			Full:        false,
			LastUpdated: currentLastUpdated,
			Count:       currentCount,
		}
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	if len(d.entries) == 0 {
		return DeltaResponse{Full: true, LastUpdated: currentLastUpdated, Count: currentCount}
	}

	// Ensure our recorded chain actually reaches back to `since` and reaches up
	// to `currentLastUpdated` (within 1s tolerance for timestamp rounding).
	earliest := d.entries[0].From
	latest := d.entries[len(d.entries)-1].To
	if since.Before(earliest.Add(-time.Second)) || currentLastUpdated.After(latest.Add(time.Second)) {
		return DeltaResponse{Full: true, LastUpdated: currentLastUpdated, Count: currentCount}
	}

	upserts := make(map[string]plex.MediaItem)
	removed := make(map[string]struct{})
	for _, e := range d.entries {
		if !e.To.After(since) {
			continue
		}
		for _, id := range e.Removed {
			delete(upserts, id)
			removed[id] = struct{}{}
		}
		for _, it := range e.Upserted {
			id := ItemID(it)
			delete(removed, id)
			upserts[id] = it
		}
	}

	totalChanged := len(upserts) + len(removed)
	if totalChanged > maxDeltaItemsTotal || (currentCount > 0 && float64(totalChanged) > float64(currentCount)*deltaMaxRatio) {
		return DeltaResponse{Full: true, LastUpdated: currentLastUpdated, Count: currentCount}
	}

	upsertedSlice := make([]plex.MediaItem, 0, len(upserts))
	for _, it := range upserts {
		upsertedSlice = append(upsertedSlice, it)
	}
	removedSlice := make([]string, 0, len(removed))
	for id := range removed {
		removedSlice = append(removedSlice, id)
	}
	sort.Strings(removedSlice)

	return DeltaResponse{
		Full:        false,
		LastUpdated: currentLastUpdated,
		Count:       currentCount,
		Upserted:    upsertedSlice,
		Removed:     removedSlice,
	}
}

// ProgressEntry is one item's watch progress with an LWW timestamp (Unix seconds).
type ProgressEntry struct {
	OffsetMs   int   `json:"offsetMs"`
	DurationMs int   `json:"durationMs"`
	UpdatedAt  int64 `json:"updatedAt"`
	Finished   bool  `json:"finished"`
}

// ProgressSet is the wire & disk format for GET/POST /progress.
// Keys are ItemID ("ServerName" + "Key") matching iOS MediaItem.id.
type ProgressSet struct {
	Version int                      `json:"version"`
	Items   map[string]ProgressEntry `json:"items"`
}

// ProgressStore manages persisted LWW watch progress shared over LAN sync.
type ProgressStore struct {
	mu  sync.RWMutex
	set ProgressSet
}

// NewProgressStore creates a ProgressStore, loading any existing progress.json.
func NewProgressStore() *ProgressStore {
	s := &ProgressStore{
		set: ProgressSet{Version: 1, Items: map[string]ProgressEntry{}},
	}
	s.load()
	return s
}

func progressStorePath() (string, error) {
	dir, err := config.GetCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "progress_sync.json"), nil
}

func (s *ProgressStore) load() {
	path, err := progressStorePath()
	if err != nil {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var set ProgressSet
	if json.Unmarshal(data, &set) == nil && set.Items != nil {
		if set.Version == 0 {
			set.Version = 1
		}
		s.set = set
	}
}

func (s *ProgressStore) saveLocked() {
	path, err := progressStorePath()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return
	}
	data, err := json.Marshal(s.set)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".progress-sync-*.json.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Rename(tmpPath, path)
}

// Export returns the current progress set as JSON.
func (s *ProgressStore) Export() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return json.Marshal(s.set)
}

// Record updates a single item's progress if its timestamp is >= existing.
func (s *ProgressStore) Record(itemID string, entry ProgressEntry) bool {
	if itemID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.set.Items[itemID]; ok && existing.UpdatedAt > entry.UpdatedAt {
		return false
	}
	s.set.Items[itemID] = entry
	s.saveLocked()
	return true
}

// MergeData merges an incoming ProgressSet JSON using LWW by UpdatedAt.
// Returns the entries that were newer than local state (for applying to an
// in-memory media cache) and whether anything changed.
func (s *ProgressStore) MergeData(data []byte) (map[string]ProgressEntry, bool, error) {
	var incoming ProgressSet
	if err := json.Unmarshal(data, &incoming); err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set.Items == nil {
		s.set.Items = map[string]ProgressEntry{}
	}
	applied := map[string]ProgressEntry{}
	for id, entry := range incoming.Items {
		if id == "" {
			continue
		}
		if cur, ok := s.set.Items[id]; ok {
			if cur.UpdatedAt > entry.UpdatedAt {
				continue
			}
			if cur.UpdatedAt == entry.UpdatedAt && cur == entry {
				continue
			}
		}
		s.set.Items[id] = entry
		applied[id] = entry
	}
	if len(applied) > 0 {
		s.saveLocked()
		return applied, true, nil
	}
	return nil, false, nil
}

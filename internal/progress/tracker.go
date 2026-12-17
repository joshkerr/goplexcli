package progress

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/joshkerr/goplexcli/internal/plex"
)

// Position change threshold in seconds - only report if position changed by more than this
const minPositionChangeSec = 5.0

// Tracker monitors MPV playback and reports progress to Plex.
type Tracker struct {
	items      []*plex.MediaItem
	mpv        *MPVClient
	plexClient *plex.Client
	index      int
	mu         sync.RWMutex
	stopCh     chan struct{}
	stopOnce   sync.Once
	wg         sync.WaitGroup
	// offsets records the last reported playback position (milliseconds) for
	// each played item by playlist index. Used to flush progress into the
	// local cache after playback so items appear in "Continue Watching"
	// without a full reindex.
	offsets map[int]int
}

// NewTracker creates a new progress tracker.
func NewTracker(items []*plex.MediaItem, mpv *MPVClient, plexClient *plex.Client) *Tracker {
	return &Tracker{
		items:      items,
		mpv:        mpv,
		plexClient: plexClient,
		stopCh:     make(chan struct{}),
		offsets:    make(map[int]int),
	}
}

// CurrentIndex returns the current playlist index.
func (t *Tracker) CurrentIndex() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.index
}

// SetIndex sets the current playlist index.
func (t *Tracker) SetIndex(idx int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if idx >= 0 && idx < len(t.items) {
		t.index = idx
	}
}

// CurrentMedia returns the currently playing media item.
func (t *Tracker) CurrentMedia() *plex.MediaItem {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.index >= 0 && t.index < len(t.items) {
		return t.items[t.index]
	}
	return nil
}

// extractRatingKey extracts the numeric rating key from a Plex media key.
// e.g., "/library/metadata/12345" -> "12345"
func extractRatingKey(key string) string {
	parts := strings.Split(key, "/")
	if len(parts) > 0 {
		return parts[len(parts)-1]
	}
	return key
}

// Start begins tracking playback progress.
// It polls MPV every interval and reports to Plex.
func (t *Tracker) Start(ctx context.Context, interval time.Duration) {
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		t.trackLoop(ctx, interval)
	}()
}

// Stop stops the progress tracker. It is safe to call multiple times.
func (t *Tracker) Stop() {
	t.stopOnce.Do(func() {
		close(t.stopCh)
	})
	t.wg.Wait()
}

// Progress returns the last reported playback position (milliseconds) for each
// played item, keyed by the item's Plex media key. Call after Stop so the
// tracking goroutine has finished recording the final position.
func (t *Tracker) Progress() map[string]int {
	t.mu.RLock()
	defer t.mu.RUnlock()

	out := make(map[string]int, len(t.offsets))
	for index, offsetMs := range t.offsets {
		if index >= 0 && index < len(t.items) {
			out[t.items[index].Key] = offsetMs
		}
	}
	return out
}

// trackLoop is the main tracking loop.
func (t *Tracker) trackLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastPos float64
	lastIndex := -1

	// Wait for MPV to be ready and report initial position
	// MPV needs time to load the video before time-pos is available
	t.waitForReadyAndReport(&lastPos, &lastIndex, ctx)

	for {
		select {
		case <-ctx.Done():
			t.reportFinalPosition(lastPos, lastIndex)
			return
		case <-t.stopCh:
			t.reportFinalPosition(lastPos, lastIndex)
			return
		case <-ticker.C:
			t.tick(&lastPos, &lastIndex)
		}
	}
}

// waitForReadyAndReport waits for MPV to be ready and reports initial position.
// MPV needs time to load the video before properties like time-pos are available.
func (t *Tracker) waitForReadyAndReport(lastPos *float64, lastIndex *int, ctx context.Context) {
	// Try every second for up to 30 seconds for MPV to be ready
	for i := 0; i < 30; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(1 * time.Second):
		}

		// Try to get playlist position
		playlistPos, err := t.mpv.GetPlaylistPos()
		if err != nil {
			continue
		}

		// Try to get time position
		pos, err := t.mpv.GetTimePos()
		if err != nil {
			continue
		}

		// MPV is ready - report initial position
		*lastIndex = playlistPos
		*lastPos = pos
		t.SetIndex(playlistPos)
		t.reportPosition(playlistPos, pos, "playing")
		return
	}
}

// tick performs one tracking iteration.
func (t *Tracker) tick(lastPos *float64, lastIndex *int) {
	if t.mpv == nil {
		return
	}

	// Get current playlist position
	playlistPos, err := t.mpv.GetPlaylistPos()
	if err != nil {
		// MPV may have exited
		return
	}

	// Check if playlist position changed
	if playlistPos != *lastIndex {
		// Report final position for previous item
		if *lastIndex >= 0 && *lastIndex < len(t.items) {
			t.reportPosition(*lastIndex, *lastPos, "stopped")
		}
		*lastIndex = playlistPos
		t.SetIndex(playlistPos)
		*lastPos = 0
	}

	// Get current time position
	pos, err := t.mpv.GetTimePos()
	if err != nil {
		return
	}

	// Only report if position changed significantly
	if math.Abs(pos-*lastPos) > minPositionChangeSec {
		// Get pause state
		paused, err := t.mpv.GetPaused()
		if err != nil {
			paused = false
		}

		state := "playing"
		if paused {
			state = "paused"
		}

		t.reportPosition(playlistPos, pos, state)
		*lastPos = pos
	}
}

// reportPosition reports the current playback position to Plex.
func (t *Tracker) reportPosition(index int, posSeconds float64, state string) {
	if index < 0 || index >= len(t.items) {
		return
	}

	media := t.items[index]
	timeMs := int(posSeconds * 1000)

	// Record the latest position so it can be flushed into the local cache
	// when playback ends. This happens regardless of whether Plex reporting
	// is available, so "Continue Watching" stays accurate even offline.
	t.mu.Lock()
	t.offsets[index] = timeMs
	t.mu.Unlock()

	if t.plexClient == nil {
		return
	}

	ratingKey := extractRatingKey(media.Key)
	err := t.plexClient.UpdateTimeline(ratingKey, state, timeMs, media.Duration)
	if err != nil {
		log.Printf("Failed to update timeline: %v", err)
	}
}

// reportFinalPosition reports the final position when playback ends.
// Uses the last known position since MPV may have already exited, and
// refines it only with a positive same-item position: after EOF MPV can
// reset time-pos/playlist-pos to 0 or the next item, and overwriting the
// last known position with that would erase watched/resume state.
func (t *Tracker) reportFinalPosition(lastPos float64, lastIndex int) {
	pos := lastPos
	index := lastIndex
	if t.mpv != nil {
		currentPos, posErr := t.mpv.GetTimePos()
		currentIndex, idxErr := t.mpv.GetPlaylistPos()
		if index < 0 && idxErr == nil && currentIndex >= 0 && currentIndex < len(t.items) {
			index = currentIndex
			if posErr == nil && currentPos > 0 {
				pos = currentPos
			}
		} else if idxErr != nil || currentIndex == index {
			// Same item still selected (or MPV can't report its index):
			// take a newer positive position, but never replace the last
			// known one with 0 after an EOF reset.
			if posErr == nil && currentPos > 0 {
				pos = currentPos
			}
		}
		// A different currentIndex means MPV already advanced to the next
		// playlist item; keep the previous item's last known position.
	}

	// Local offset capture does not need a Plex client (reportPosition
	// records it before the nil-client check), so don't bail out when the
	// server is unavailable.
	if index >= 0 && index < len(t.items) && pos > 0 {
		t.reportPosition(index, pos, "stopped")
	}
}

// FormatDuration formats milliseconds as HH:MM:SS or MM:SS.
func FormatDuration(ms int) string {
	totalSecs := ms / 1000
	hours := totalSecs / 3600
	mins := (totalSecs % 3600) / 60
	secs := totalSecs % 60

	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, mins, secs)
	}
	return fmt.Sprintf("%d:%02d", mins, secs)
}

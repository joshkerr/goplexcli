package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/lansync"
	"github.com/joshkerr/goplexcli/internal/libserver"
	"github.com/joshkerr/goplexcli/internal/player"
	"github.com/joshkerr/goplexcli/internal/plex"
	"github.com/joshkerr/goplexcli/internal/progress"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Play streams one or more cached items in MPV as a playlist, tracking progress
// back to Plex and flushing resume positions into the local cache on exit. It
// mirrors the CLI's playback path (cmd/goplexcli/main.go) but emits Wails
// events instead of writing to a terminal.
//
// keys are Plex metadata keys (as returned in MediaDTO.Key). resume, when true,
// starts the first item from its saved position. Play returns once MPV exits.
func (a *App) Play(keys []string, resume bool) error {
	if len(keys) == 0 {
		return fmt.Errorf("no items to play")
	}

	cfg := a.config()
	if !player.IsAvailable(cfg.MPVPath) {
		return fmt.Errorf("mpv is not installed - install mpv to play media")
	}

	c := a.media()
	if c == nil {
		return fmt.Errorf("media cache is empty - build your library first")
	}

	// Resolve items in the requested order using the cached mediaIndex.
	items, missing, err := a.resolveItems(c, keys)
	if err != nil {
		return err
	}

	a.emitPlaybackStatus("preparing", items, "")
	if len(missing) > 0 {
		a.emitPlaybackStatus("warning", items, fmt.Sprintf(
			"%d of %d items not in cache — playing the rest", len(missing), len(keys)))
	}

	// Resolve each item's stream URL with automatic failover to any configured
	// server or local-library fallback URL. Progress reporting uses the first
	// item's winning client so timeline updates reach the same endpoint.
	var client *plex.Client
	var streamURLs []string
	var subtitles [][]string
	for i, it := range items {
		itemClient, st, e := resolveStreamWithFailover(cfg, it)
		if e != nil {
			return fmt.Errorf("failed to get stream URL for %s: %w", it.FormatMediaTitle(), e)
		}
		if i == 0 {
			client = itemClient
		}
		streamURLs = append(streamURLs, st.URL)
		if _, selected := selectedSubtitle(it); selected != "" {
			// Keep the chosen track unambiguous even if the server lists
			// multiple external tracks in the same language.
			st.SubtitleURLs = []string{selected}
		}
		subtitles = append(subtitles, st.SubtitleURLs)
	}

	startPos := 0
	if resume && len(items) == 1 && items[0].ViewOffset > 0 {
		startPos = items[0].ViewOffset / 1000
	}

	// Place mpv on the chosen monitor (or follow this app's window), and load
	// the next-screen script when more than one monitor exists.
	plan := player.PlanScreen(playerScreens(a.mpvScreens()), player.PinScreen, cfg.PlayerScreen)
	opts := player.PlaybackOptions{
		StartPos:   startPos,
		Subtitles:  subtitles,
		Fullscreen: runtime.GOOS != "darwin",
		Screen:     &plan,
	}

	defer a.emitPlaybackStatus("stopped", items, "")
	play := func() (bool, error) {
		return a.playAttempt(items, client, streamURLs, cfg.MPVPath, opts)
	}
	played, err := play()
	var failure *player.PlaybackError
	if runtime.GOOS != "darwin" || played || !errors.As(err, &failure) || failure.ExitCode != 2 {
		return err
	}

	// On macOS mpv can fail to reach a LAN server that just answered our
	// metadata request. Retry once through the app, with a fresh IPC client.
	closeRelay, relayErr := relayPlayback(streamURLs, subtitles)
	if relayErr != nil {
		return err
	}
	defer closeRelay()
	a.emitPlaybackStatus("preparing", items, "")
	_, err = play()
	return err
}

// playAttempt reports whether mpv reached a playback position. Connecting
// to the IPC socket alone doesn't mean it managed to open the stream.
func (a *App) playAttempt(items []*plex.MediaItem, client *plex.Client, streamURLs []string, mpvPath string, opts player.PlaybackOptions) (bool, error) {
	opts.SocketPath = progress.GenerateIPCPath()
	defer os.Remove(opts.SocketPath)
	mpvClient := progress.NewMPVClient(opts.SocketPath)
	tracker := progress.NewTracker(items, mpvClient, client)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a.emitPlaybackStatus("starting", items, "")

	started := time.Now()
	var outcome *player.PlayOutcome
	errCh := make(chan error, 1)
	go func() {
		o, err := player.PlayMultipleWithOptions(streamURLs, mpvPath, opts)
		outcome = o // synchronized by the errCh send below
		cancel()
		errCh <- err
	}()

	tracking := false
	var fitWG sync.WaitGroup
	if err := mpvClient.ConnectWithContext(ctx); err == nil {
		a.emitPlaybackStatus("playing", items, "")
		tracker.Start(ctx, 10*time.Second)
		if mpvFullscreenFitEnabled {
			fitWG.Add(1)
			go func() {
				defer fitWG.Done()
				runFullscreenFit(ctx, mpvClient, mpvFitInterval, mpvFitWindow)
			}()
		}
		tracking = true
		defer func() { _ = mpvClient.Close() }()
	} else if ctx.Err() == nil {
		// mpv is running, only untracked: without this the GUI would show it
		// as still preparing until mpv exits.
		a.emitPlaybackStatus("playing", items, "")
	}

	playbackErr := <-errCh

	var played bool
	if tracking {
		tracker.Stop()
		fitWG.Wait()
		if offsets := tracker.Progress(); len(offsets) > 0 {
			played = true
			// Mutate the in-memory cache in place + schedule a debounced disk
			// save instead of dropping and re-parsing 250 MB media.json.
			a.persistPlaybackOffsets(offsets)
		}
	}

	if playbackErr == nil {
		if w := silentExitWarning(tracking, time.Since(started), outcome); w != "" {
			a.emitPlaybackStatus("warning", items, w)
		}
	}
	return played, playbackErr
}

// silentExitWarning returns a user-facing message when mpv exited "cleanly"
// without playback ever starting: no IPC connection and a near-instant exit.
// This catches streams mpv treats as played despite never showing a frame
// (e.g. an instant EOF from a broken transcode). Empty means all is well.
func silentExitWarning(tracked bool, ran time.Duration, outcome *player.PlayOutcome) string {
	if tracked || ran > 10*time.Second || outcome == nil {
		return ""
	}
	msg := fmt.Sprintf("mpv exited after %.1fs without starting playback (exit code %d)",
		ran.Seconds(), outcome.ExitCode)
	if outcome.ErrorLine != "" {
		msg += ": " + outcome.ErrorLine
	}
	return msg
}

// emitPlaybackStatus emits a playback:status Wails event. Stages: preparing,
// warning (detail holds the message), starting, playing, stopped. Errors are
// not emitted — they flow through Play's returned error instead.
func (a *App) emitPlaybackStatus(stage string, items []*plex.MediaItem, detail string) {
	title := ""
	if len(items) > 0 {
		title = items[0].FormatMediaTitle()
	}
	a.emit("playback:status", map[string]interface{}{
		"stage":  stage,
		"title":  title,
		"count":  len(items),
		"detail": detail,
	})
}

// resolveStreamWithFailover resolves an item's stream URL across its primary
// server URL and any configured fallback URL (PlexServer.FallbackURL or
// Config.LibraryFallbackURL) using a 250ms Happy-Eyeballs race so dead LAN
// addresses fail over immediately.
func resolveStreamWithFailover(cfg *config.Config, it *plex.MediaItem) (*plex.Client, plex.Stream, error) {
	isLocal := libserver.IsLocalKey(it.Key)
	candidates := cfg.CandidateURLsFor(it.ServerURL, it.ServerName, isLocal)
	if len(candidates) == 0 {
		return nil, plex.Stream{}, fmt.Errorf("item has no server URL")
	}
	tokenFor := func(base string) string {
		if isLocal && cfg.LibraryToken != "" {
			return cfg.LibraryToken
		}
		return cfg.TokenForURL(base)
	}
	if len(candidates) == 1 {
		c, err := plex.NewWithName(candidates[0], tokenFor(candidates[0]), it.ServerName)
		if err != nil {
			return nil, plex.Stream{}, err
		}
		st, err := c.GetStream(it.Key)
		if err != nil {
			return nil, plex.Stream{}, err
		}
		return c, st, nil
	}

	type result struct {
		client *plex.Client
		stream plex.Stream
		err    error
	}
	ch := make(chan result, len(candidates))
	primaryDone := make(chan struct{})
	stopFallback := make(chan struct{})
	defer close(stopFallback)

	attempt := func(base string) result {
		c, err := plex.NewWithName(base, tokenFor(base), it.ServerName)
		if err != nil {
			return result{err: err}
		}
		st, err := c.GetStream(it.Key)
		if err != nil {
			return result{err: err}
		}
		return result{client: c, stream: st}
	}

	go func() {
		res := attempt(candidates[0])
		if res.err != nil {
			close(primaryDone)
		}
		ch <- res
	}()

	go func() {
		timer := time.NewTimer(remoteHappyEyeballsDelay)
		defer timer.Stop()
		select {
		case <-stopFallback:
			return
		case <-primaryDone:
		case <-timer.C:
		}
		select {
		case <-stopFallback:
			return
		default:
		}
		ch <- attempt(candidates[1])
	}()

	var lastErr error
	for range candidates {
		res := <-ch
		if res.err == nil {
			return res.client, res.stream, nil
		}
		lastErr = res.err
	}
	return nil, plex.Stream{}, lastErr
}

// resolveItems uses the App's cached mediaIndex for O(1) lookups per key.
func (a *App) resolveItems(c *cache.Cache, keys []string) (items []*plex.MediaItem, missing []string, err error) {
	return resolveItemsWithIndex(c, a.mediaIndexFor(c), keys)
}

func resolveItemsWithIndex(c *cache.Cache, idx *mediaIndex, keys []string) (items []*plex.MediaItem, missing []string, err error) {
	if idx == nil {
		return resolveItems(c, keys)
	}
	for _, k := range keys {
		if pos, ok := idx.byKey[k]; ok && pos < len(c.Media) {
			items = append(items, &c.Media[pos])
		} else {
			missing = append(missing, k)
		}
	}
	if len(items) == 0 {
		return nil, missing, fmt.Errorf("none of the requested items were found in the cache")
	}
	return items, missing, nil
}

// resolveItems looks up cached items by key, preserving the requested order.
// Keys absent from the cache are returned in missing so the caller can warn
// rather than dropping them silently; it is an error only when nothing resolves.
func resolveItems(c *cache.Cache, keys []string) (items []*plex.MediaItem, missing []string, err error) {
	index := map[string]*plex.MediaItem{}
	for i := range c.Media {
		index[c.Media[i].Key] = &c.Media[i]
	}
	for _, k := range keys {
		if it, ok := index[k]; ok {
			items = append(items, it)
		} else {
			missing = append(missing, k)
		}
	}
	if len(items) == 0 {
		return nil, missing, fmt.Errorf("none of the requested items were found in the cache")
	}
	return items, missing, nil
}

// persistPlaybackOffsets updates the in-memory media cache in place, records
// the entries in the LAN progress store for iOS sync, invalidates hero slides,
// and schedules a debounced async disk save (avoiding dropping/re-parsing a
// 250 MB media.json after every playback).
func (a *App) persistPlaybackOffsets(offsets map[string]int) {
	if len(offsets) == 0 {
		return
	}
	c := a.media()
	if c == nil {
		persistProgress(offsets)
		return
	}
	idx := a.mediaIndexFor(c)
	now := time.Now().Unix()
	updated := false
	a.mediaMu.Lock()
	for k, offsetMs := range offsets {
		pos, ok := idx.byKey[k]
		if !ok || pos >= len(c.Media) {
			continue
		}
		item := &c.Media[pos]
		finished := false
		if item.Duration > 0 && float64(offsetMs) >= 0.9*float64(item.Duration) {
			finished = true
			if item.ViewOffset != 0 || item.ViewCount == 0 {
				item.ViewOffset = 0
				item.ViewCount++
			}
		} else {
			item.ViewOffset = offsetMs
		}
		item.LastViewedAt = now
		updated = true
		if a.lan != nil {
			a.lan.ProgressStore().Record(lansync.ItemID(*item), lansync.ProgressEntry{
				OffsetMs:   item.ViewOffset,
				DurationMs: item.Duration,
				UpdatedAt:  now,
				Finished:   finished,
			})
		}
	}
	a.mediaMu.Unlock()
	if updated {
		a.invalidateHeroCache()
		a.scheduleCacheSave(false)
	}
}

// persistProgress flushes tracked playback offsets into the local cache so
// just-watched items appear in Continue Watching immediately. Best-effort.
func persistProgress(offsets map[string]int) {
	c, err := cache.Load()
	if err != nil {
		return
	}
	if c.ApplyOffsets(offsets) {
		_ = c.Save()
	}
}

// emit is a nil-safe wrapper around the Wails event emitter.
func (a *App) emit(event string, data interface{}) {
	if a.ctx == nil {
		return
	}
	wruntime.EventsEmit(a.ctx, event, data)
}

// ---- Fullscreen-fit check ----
//
// Windows hands a new top-level mpv window to whichever monitor it likes, and
// mpv's own fullscreen placement can race its DPI-change handling when the
// monitor it lands on is scaled differently from the one the window was
// created on (a 250% laptop panel next to a 300% external display, say). When
// mpv loses that race the window reports itself fullscreen but spans only part
// of the monitor, or sits on the wrong one. Pinning the screen (see
// player.PlanScreen) keeps the window on the right monitor; once it is up, its
// size is compared with the screen's over IPC and a mismatch is repaired by
// leaving and re-entering fullscreen, which re-runs mpv's placement now that
// the DPI has settled.

// mpvFullscreenFitEnabled says whether the post-launch fullscreen check runs.
// Windows only: the DPI placement race is Windows-only, and mpv's property
// names and screen numbering only line up with ours there.
var mpvFullscreenFitEnabled = runtime.GOOS == "windows"

const (
	// The probe runs often, briefly: mpv's window is up within a second or two
	// of the socket appearing, and the check is only about initial placement.
	mpvFitInterval = 250 * time.Millisecond
	mpvFitWindow   = 8 * time.Second
	// fitRepairConfirmations is how many consecutive probes must see a mismatch
	// before it is acted on. mpv's initial fullscreen placement takes a moment,
	// and a single reading taken mid-transition would trigger a needless toggle.
	fitRepairConfirmations = 2
)

// fitProbeProps are the properties the fit check reads, in probe order:
// whether mpv is fullscreen, the window's size (osd-width/height), and the
// size of the screen it should be filling (display-width/height).
var fitProbeProps = []string{
	"fullscreen", "osd-width", "osd-height", "display-width", "display-height",
}

// fitVerdict is the fit check's conclusion so far.
type fitVerdict int

const (
	fitPending fitVerdict = iota // keep probing
	fitOK                        // the window fills the screen (or isn't fullscreen)
	fitRepair                    // toggle fullscreen to re-place the window
)

// fullscreenFit accumulates one probe's answers and judges them.
type fullscreenFit struct {
	fullscreen   bool
	osdW, osdH   float64
	dispW, dispH float64
	seen         map[string]bool
	mismatches   int
}

// observe folds one property reading into the check. Unknown names are
// ignored; an error (property unavailable until the window exists) keeps the
// check pending.
func (f *fullscreenFit) observe(name string, data interface{}, err error) fitVerdict {
	switch name {
	case "fullscreen", "osd-width", "osd-height", "display-width", "display-height":
	default:
		return fitPending
	}
	if f.seen == nil {
		f.seen = make(map[string]bool)
	}
	if err != nil {
		delete(f.seen, name)
		return fitPending
	}
	var ok bool
	switch name {
	case "fullscreen":
		f.fullscreen, ok = data.(bool)
	case "osd-width":
		f.osdW, ok = data.(float64)
	case "osd-height":
		f.osdH, ok = data.(float64)
	case "display-width":
		f.dispW, ok = data.(float64)
	case "display-height":
		f.dispH, ok = data.(float64)
	}
	if !ok {
		delete(f.seen, name)
		return fitPending
	}
	f.seen[name] = true
	// display-height is the last reply of a probe, so judge a whole probe only
	// once it has arrived and every other value is present.
	if name != "display-height" || len(f.seen) < len(fitProbeProps) {
		return fitPending
	}
	return f.judge()
}

// judge decides from one complete probe.
func (f *fullscreenFit) judge() fitVerdict {
	if !f.fullscreen {
		// Nothing to fix: the user has already left fullscreen themselves.
		return fitOK
	}
	if f.osdW <= 0 || f.osdH <= 0 || f.dispW <= 0 || f.dispH <= 0 {
		// The window isn't up yet.
		return fitPending
	}
	if f.osdW == f.dispW && f.osdH == f.dispH {
		return fitOK
	}
	f.mismatches++
	if f.mismatches < fitRepairConfirmations {
		return fitPending
	}
	return fitRepair
}

// probeFullscreenFit reads one probe's properties over IPC, returning the
// verdict and whether the connection is still usable.
func probeFullscreenFit(client *progress.MPVClient, f *fullscreenFit) (fitVerdict, bool) {
	verdict := fitPending
	for _, name := range fitProbeProps {
		data, err := client.GetProperty(name)
		if err != nil && !strings.HasPrefix(err.Error(), "MPV error: ") {
			return fitPending, false // connection is gone
		}
		if v := f.observe(name, data, err); v > verdict {
			verdict = v
		}
		if verdict == fitOK {
			break
		}
	}
	return verdict, true
}

// runFullscreenFit probes mpv until the window is verified fullscreen, one
// repair has been issued, playback ends, or the window expires.
func runFullscreenFit(ctx context.Context, client *progress.MPVClient, interval, window time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	deadline := time.NewTimer(window)
	defer deadline.Stop()
	var fit fullscreenFit
	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-ticker.C:
			verdict, alive := probeFullscreenFit(client, &fit)
			switch verdict {
			case fitRepair:
				// Leave and re-enter fullscreen, which makes mpv place the
				// window again from its current, settled monitor and DPI.
				_ = client.SetProperty("fullscreen", false)
				_ = client.SetProperty("fullscreen", true)
				return
			case fitOK:
				return
			}
			if !alive {
				return
			}
		}
	}
}

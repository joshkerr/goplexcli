package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshkerr/goplexcli/internal/artwork"
	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/download"
	"github.com/joshkerr/goplexcli/internal/favorites"
	"github.com/joshkerr/goplexcli/internal/lansync"
	"github.com/joshkerr/goplexcli/internal/library"
	"github.com/joshkerr/goplexcli/internal/player"
	"github.com/joshkerr/goplexcli/internal/plex"
	"github.com/joshkerr/goplexcli/internal/subtitles"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sync/singleflight"
)

// App is the Wails backend. Its exported methods are bound into the frontend as
// async JS functions. It holds the Wails context (needed to emit events) and a
// cached copy of the user config. All heavy lifting is delegated to the shared
// internal packages.
type App struct {
	wyzie subtitles.Wyzie
	ctx   context.Context

	mu  sync.RWMutex
	cfg *config.Config

	// pendingToken/pendingUser/pendingServers hold the auth token and server
	// list captured by Login until the user confirms a server selection via
	// SaveServers. The server list is kept so each saved server can be paired
	// with its per-server access token (required for shared, non-owner users).
	pendingToken   string
	pendingUser    string
	pendingServers []plex.Server

	// busy guards long-running, mutually-exclusive operations (reindex) so the
	// UI can't kick off two at once.
	busy sync.Mutex

	// dlMu serializes rclone transfers so only one file downloads at a time,
	// even across separate Download() calls; queued jobs report "pending" until
	// their turn. dlSeq makes job IDs unique across calls and orders the
	// Downloads panel (newest first).
	dlMu  sync.Mutex
	dlSeq atomic.Int64

	// dlStateMu guards dlHist, dlCancels, and dlPauseReq. dlHist tracks every
	// download (live and finished) for the Downloads panel; terminal entries
	// persist to downloads.json in the cache dir so history survives
	// relaunches. dlCancels holds the cancel func for the in-flight rclone
	// transfer. dlPauseReq marks in-flight transfers whose cancel was a user
	// pause, so runRclone records them as "paused" instead of "cancelled".
	dlStateMu  sync.Mutex
	dlHist     map[string]*DownloadProgress
	dlCancels  map[string]context.CancelFunc
	dlPauseReq map[string]bool

	// quitting is set during shutdown so killed transfers keep their on-disk
	// "in_progress"/"pending" state (and restart next launch) instead of
	// being recorded as cancelled.
	quitting atomic.Bool

	// mediaMu/media memoize the parsed media cache in memory. The on-disk
	// media.json can be tens of MB for large libraries (20k+ items), so loading
	// and JSON-decoding it on every browse/search call would make the UI
	// unresponsive. We parse it once and reuse it, refreshing only after a
	// reindex or an explicit invalidation.
	mediaMu    sync.RWMutex
	mediaCache *cache.Cache

	// simMu/simIdx memoize the "More like this" similarity index (TF-IDF over
	// summaries plus metadata sets). simBuiltFrom records which media cache
	// generation it was built from, so a reindex or LAN sync transparently
	// triggers a rebuild on the next SimilarItems call.
	simMu        sync.Mutex
	simIdx       *similarIndex
	simBuiltFrom *cache.Cache

	// idxMu/mediaIdx key the in-memory media cache by item key and by show
	// (ParentTitle), in cache order. Built lazily once per cache generation
	// so GetItem / show detail / season lookups are O(1) map hits instead of
	// linear scans over tens of thousands of items on every drawer open.
	idxMu        sync.Mutex
	mediaIdx     *mediaIndex
	idxBuiltFrom *cache.Cache

	// fav is the favorites store (movie keys and synthetic "show:<title>"
	// keys), shared with the LAN sync server so peers can read and merge it.
	fav *favorites.Store

	posters *posterCache

	// lan advertises this instance's media cache on the LAN and pulls a newer
	// cache from a peer (the "Sync from LAN" action).
	lan *lansync.Server

	// lib serves this machine's locally indexed items (streaming, artwork,
	// playback progress) while the GUI is open; nil when it failed to start.
	lib *library.Service
	// saveMu/saveTimer coalesce cache writes triggered by playback reports.
	saveMu    sync.Mutex
	saveTimer *time.Timer

	// art embeds cover art into completed downloads; built lazily from
	// config and dropped when settings change.
	artMu sync.Mutex
	art   *artwork.Processor

	// heroMu/heroCache memoize on-demand TMDB + Plex metadata enrichments for
	// Hero Showcase slides during the session; singleflight coalesces parallel
	// requests for the same key.
	heroMu    sync.RWMutex
	heroCache map[string]HeroEnrichmentDTO
	heroGroup singleflight.Group
}

// NewApp creates a new App. Config is loaded lazily in startup.
func NewApp() *App {
	a := &App{
		posters:    newPosterCache(http.DefaultClient),
		dlHist:     make(map[string]*DownloadProgress),
		dlCancels:  make(map[string]context.CancelFunc),
		dlPauseReq: make(map[string]bool),
		fav:        favorites.NewStore(),
		heroCache:  make(map[string]HeroEnrichmentDTO),
	}
	a.lan = a.newSyncServer()
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.restoreWindowState(ctx)
	slimTitleBar()
	if jobs := a.loadDownloadHistory(); len(jobs) > 0 {
		go a.resumeDownloads(jobs)
	}
	if err := a.posters.start(); err != nil {
		fmt.Printf("poster cache server unavailable: %v\n", err)
	}
	if err := a.lan.Start(); err != nil {
		fmt.Printf("lan cache sync unavailable: %v\n", err)
	} else if err := a.lan.AdvertiseError(); err != nil {
		fmt.Printf("lan cache sync discovery disabled: %v\n", err)
	}
	go a.syncFavoritesAtStartup()
	if cfg, err := config.Load(); err == nil {
		a.mu.Lock()
		a.cfg = cfg
		a.mu.Unlock()
	}
	a.startLibraryServer()
	go a.posters.prune()
}

func (a *App) shutdown(ctx context.Context) {
	// Kill any in-flight rclone transfer rather than orphaning it. quitting
	// makes runRclone leave the job's persisted "in_progress" state alone, so
	// the download restarts on the next launch.
	a.quitting.Store(true)
	a.dlStateMu.Lock()
	for _, cancel := range a.dlCancels {
		cancel()
	}
	a.dlStateMu.Unlock()

	// Bound the teardown: the app stays alive until this returns, so a stuck
	// poster fetch or a wedged mDNS stack must not block quitting. The ctx
	// Wails passes here is never cancelled, so impose our own deadline and
	// give up on stragglers — the process is exiting anyway.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); a.posters.close(ctx) }()
		go func() { defer wg.Done(); a.lan.Close(ctx) }()
		go func() {
			defer wg.Done()
			if a.lib != nil {
				a.lib.Close(ctx)
			}
		}()
		wg.Wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// config returns the in-memory config, loading it from disk if needed.
func (a *App) config() *config.Config {
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	if cfg != nil {
		return cfg
	}
	loaded, err := config.Load()
	if err != nil || loaded == nil {
		loaded = &config.Config{}
	}
	a.mu.Lock()
	a.cfg = loaded
	a.mu.Unlock()
	return loaded
}

// reloadConfig forces a fresh read from disk into memory.
func (a *App) reloadConfig() *config.Config {
	cfg, err := config.Load()
	if err != nil || cfg == nil {
		cfg = &config.Config{}
	}
	a.mu.Lock()
	a.cfg = cfg
	a.mu.Unlock()
	return cfg
}

// emitToast surfaces a message in the frontend's toast stack (the "toast"
// event). Background flows (goroutines with no bound-call return path) use
// this so their outcomes — especially failures — stay visible.
func (a *App) emitToast(kind, message string) {
	if a.ctx == nil {
		return
	}
	wruntime.EventsEmit(a.ctx, "toast", map[string]string{"kind": kind, "message": message})
}

// ---- DTOs exposed to the frontend ----

// StatusDTO describes the app's readiness on launch so the frontend can route
// to login, first-run indexing, or the library.
type StatusDTO struct {
	Configured        bool     `json:"configured"`
	HasCache          bool     `json:"hasCache"`
	CacheCount        int      `json:"cacheCount"`
	LastUpdated       string   `json:"lastUpdated"`
	MovieCount        int      `json:"movieCount"`
	ShowCount         int      `json:"showCount"`
	EpisodeCount      int      `json:"episodeCount"`
	MPVAvailable      bool     `json:"mpvAvailable"`
	RcloneAvailable   bool     `json:"rcloneAvailable"`
	RclonecpAvailable bool     `json:"rclonecpAvailable"`
	ServerNames       []string `json:"serverNames"`
	// HasPlex/HasLibraries say which index sources are configured; the
	// frontend offers Plex login or local folders accordingly.
	HasPlex      bool     `json:"hasPlex"`
	HasLibraries bool     `json:"hasLibraries"`
	LibraryNames []string `json:"libraryNames"`
}

// ServerDTO is a Plex server discovered during login.
type ServerDTO struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Local bool   `json:"local"`
	Owned bool   `json:"owned"`
}

// ServerSelection is a server the user chose to enable, sent back on save.
type ServerSelection struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// ConfigDTO is the subset of config the Settings view edits.
type ConfigDTO struct {
	DownloadDir      string `json:"downloadDir"`
	MPVPath          string `json:"mpvPath"`
	RclonePath       string `json:"rclonePath"`
	RclonecpPath     string `json:"rclonecpPath"`
	AutoSendRclonecp bool   `json:"autoSendRclonecp"`
	SlowDeviceMode   bool   `json:"slowDeviceMode"`
	SortDownloads    bool   `json:"sortDownloads"`
	SyncPeer         string `json:"syncPeer"`
	SyncFallbackPeer string `json:"syncFallbackPeer"`
	// Local library settings.
	TMDBAPIKey   string `json:"tmdbApiKey"`
	LibraryURL   string `json:"libraryUrl"`
	LibraryName  string `json:"libraryName"`
	LibraryProbe bool   `json:"libraryProbe"`
	// Artwork embedding for downloads.
	ArtworkEmbed       bool   `json:"artworkEmbed"`
	ArtworkOrientation string `json:"artworkOrientation"` // "horizontal" | "vertical"
	// Play on: 0 follows the GUI window, N is screen N (see Screens).
	PlayerScreen int `json:"playerScreen"`
}

// ---- Bound methods: status & config ----

// GetStatus reports configuration and cache readiness for routing on launch.
func (a *App) GetStatus() StatusDTO {
	cfg := a.reloadConfig()

	dto := StatusDTO{
		MPVAvailable:    player.IsAvailable(cfg.MPVPath),
		RcloneAvailable: download.IsAvailable(cfg.RclonePath),
	}
	_, rcpErr := a.findRclonecp()
	dto.RclonecpAvailable = rcpErr == nil
	dto.Configured = cfg.Validate() == nil
	dto.HasPlex = cfg.HasPlex()
	for _, s := range cfg.Servers {
		dto.ServerNames = append(dto.ServerNames, s.Name)
	}
	for _, lib := range cfg.GetEnabledLibraries() {
		dto.LibraryNames = append(dto.LibraryNames, lib.Name)
	}
	dto.HasLibraries = len(dto.LibraryNames) > 0

	if mediaCache := a.media(); mediaCache != nil {
		dto.CacheCount = len(mediaCache.Media)
		dto.HasCache = dto.CacheCount > 0
		if !mediaCache.LastUpdated.IsZero() {
			dto.LastUpdated = mediaCache.LastUpdated.Format("Jan 2, 2006 3:04 PM")
		}
		shows := map[string]struct{}{}
		for i := range mediaCache.Media {
			switch mediaCache.Media[i].Type {
			case "movie":
				dto.MovieCount++
			case "episode":
				dto.EpisodeCount++
				if mediaCache.Media[i].ParentTitle != "" {
					shows[mediaCache.Media[i].ParentTitle] = struct{}{}
				}
			}
		}
		dto.ShowCount = len(shows)
	}

	return dto
}

// Login authenticates with Plex and returns the available servers. It does not
// persist anything; the frontend follows up with SaveServers.
func (a *App) Login(username, password string) ([]ServerDTO, error) {
	if username == "" || password == "" {
		return nil, fmt.Errorf("username and password are required")
	}
	token, servers, err := plex.Authenticate(username, password)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.pendingToken = token
	a.pendingUser = username
	a.pendingServers = servers
	a.mu.Unlock()

	out := make([]ServerDTO, 0, len(servers))
	for _, s := range servers {
		out = append(out, ServerDTO{Name: s.Name, URL: s.URL, Local: s.Local, Owned: s.Owned})
	}
	return out, nil
}

// SaveServers persists the chosen servers (all enabled) plus the auth token
// captured during the most recent Login.
func (a *App) SaveServers(selections []ServerSelection) error {
	a.mu.RLock()
	token := a.pendingToken
	user := a.pendingUser
	pendingServers := a.pendingServers
	a.mu.RUnlock()
	if token == "" {
		return fmt.Errorf("not logged in - call Login first")
	}
	if len(selections) == 0 {
		return fmt.Errorf("select at least one server")
	}

	cfg := a.config()
	cfg.PlexToken = token
	if user != "" {
		cfg.PlexUsername = user
	}
	// Per-server access tokens from the Login discovery, keyed by server name.
	// Shared (non-owner) users need these: the server rejects their account
	// token with a 401.
	accessTokens := make(map[string]string, len(pendingServers))
	for _, ps := range pendingServers {
		accessTokens[ps.Name] = ps.AccessToken
	}

	cfg.Servers = cfg.Servers[:0]
	for _, s := range selections {
		cfg.Servers = append(cfg.Servers, config.PlexServer{Name: s.Name, URL: s.URL, Token: accessTokens[s.Name], Enabled: true})
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}
	a.reloadConfig()
	return nil
}

// GetConfig returns the editable settings.
func (a *App) GetConfig() ConfigDTO {
	cfg := a.config()
	return ConfigDTO{
		DownloadDir:      cfg.DownloadDir,
		MPVPath:          cfg.MPVPath,
		RclonePath:       cfg.RclonePath,
		RclonecpPath:     cfg.RclonecpPath,
		AutoSendRclonecp: cfg.AutoSendRclonecp,
		SlowDeviceMode:   cfg.SlowDeviceMode,
		SortDownloads:    cfg.SortDownloads,
		SyncPeer:         cfg.SyncPeer,
		SyncFallbackPeer: cfg.SyncFallbackPeer,
		TMDBAPIKey:       cfg.TMDBAPIKey,
		LibraryURL:       cfg.LibraryURL,
		LibraryName:      cfg.LibraryName,
		LibraryProbe:     cfg.LibraryProbe,
		ArtworkEmbed:     cfg.ArtworkEnabled(),
		ArtworkOrientation: func() string {
			if cfg.ArtworkOrientation == "vertical" {
				return "vertical"
			}
			return "horizontal"
		}(),
		PlayerScreen: max(0, cfg.PlayerScreen),
	}
}

// SaveConfig updates the editable settings and persists them.
func (a *App) SaveConfig(dto ConfigDTO) error {
	cfg := a.config()
	cfg.DownloadDir = dto.DownloadDir
	cfg.MPVPath = dto.MPVPath
	cfg.RclonePath = dto.RclonePath
	cfg.RclonecpPath = strings.TrimSpace(dto.RclonecpPath)
	cfg.AutoSendRclonecp = dto.AutoSendRclonecp
	cfg.SlowDeviceMode = dto.SlowDeviceMode
	cfg.SortDownloads = dto.SortDownloads
	cfg.SyncPeer = strings.TrimSpace(dto.SyncPeer)
	cfg.SyncFallbackPeer = strings.TrimSpace(dto.SyncFallbackPeer)
	cfg.TMDBAPIKey = strings.TrimSpace(dto.TMDBAPIKey)
	cfg.LibraryURL = strings.TrimSpace(dto.LibraryURL)
	cfg.LibraryName = strings.TrimSpace(dto.LibraryName)
	cfg.LibraryProbe = dto.LibraryProbe
	if dto.ArtworkEmbed {
		cfg.Artwork = ""
	} else {
		cfg.Artwork = "off"
	}
	if dto.ArtworkOrientation == "vertical" {
		cfg.ArtworkOrientation = "vertical"
	} else {
		cfg.ArtworkOrientation = ""
	}
	cfg.PlayerScreen = max(0, dto.PlayerScreen)
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}
	a.reloadConfig()
	a.invalidateArtworkProcessor()
	a.invalidateHeroCache()
	return nil
}

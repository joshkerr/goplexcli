package libserver

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	streamTicketTTL      = 6 * time.Hour
	streamProbeCacheMax  = 512
	hlsIdleTTL           = 5 * time.Minute
	hlsReapEvery         = 15 * time.Second
	hlsMaxLeadSegments   = 45 // 180s (3 min) of 4s fMP4 segments pre-buffered on server
	hlsRetainBehindSegs  = 12 // 48s retained behind playhead for instant rewind
	hlsMaxActiveSessions = 6

	pipeChunkBytes       = 256 << 10 // 256 KiB per read chunk from ffmpeg stdout
	pipeMaxChunks        = 256       // 256 * 256 KiB = 64 MiB server RAM read-ahead per stream
	pipeBufferCapBytes   = pipeChunkBytes * pipeMaxChunks
	pipeFlushBytes       = 1 << 20 // coalesce HTTP flushes to 1 MiB once streaming starts
	pipeStatsRetention   = 45 * time.Second
	pipeMaxSavedSessions = 24
)

// StreamVideoInfo describes the primary video track for browser capability checks.
type StreamVideoInfo struct {
	Codec              string  `json:"codec"`
	Profile            string  `json:"profile,omitempty"`
	Width              int     `json:"width"`
	Height             int     `json:"height"`
	FPS                float64 `json:"fps,omitempty"`
	HDR                bool    `json:"hdr,omitempty"`
	TenBit             bool    `json:"tenBit,omitempty"`
	DolbyVisionProfile int     `json:"dolbyVisionProfile,omitempty"`
	MimeCodecs         string  `json:"mimeCodecs,omitempty"`
}

// StreamAudioTrack describes one selectable audio track.
type StreamAudioTrack struct {
	Ordinal       int    `json:"ordinal"`
	StreamIndex   int    `json:"streamIndex"`
	Codec         string `json:"codec"`
	Channels      int    `json:"channels"`
	Layout        string `json:"layout,omitempty"`
	Language      string `json:"language,omitempty"`
	Label         string `json:"label"`
	Default       bool   `json:"default,omitempty"`
	BrowserNative bool   `json:"browserNative,omitempty"`
}

// StreamSubtitleTrack describes one embedded or sidecar text subtitle track.
type StreamSubtitleTrack struct {
	ID           string `json:"id"`
	Source       string `json:"source"` // "embedded" or "sidecar"
	StreamIndex  int    `json:"streamIndex,omitempty"`
	SidecarIndex int    `json:"sidecarIndex"`
	Codec        string `json:"codec,omitempty"`
	Language     string `json:"language,omitempty"`
	Label        string `json:"label"`
	Forced       bool   `json:"forced,omitempty"`
	Default      bool   `json:"default,omitempty"`
}

// StreamChapter is one named chapter timestamp range.
type StreamChapter struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Title string  `json:"title"`
}

// StreamInfoResponse is the /api/v1/stream/info reply.
type StreamInfoResponse struct {
	ID             string                `json:"id"`
	Title          string                `json:"title,omitempty"`
	Container      string                `json:"container"`
	Size           int64                 `json:"size"`
	Duration       float64               `json:"duration"`
	BitrateBps     int64                 `json:"bitrateBps,omitempty"`
	ServerBufferMB int                   `json:"serverBufferMB,omitempty"`
	ViaTunnel      bool                  `json:"viaTunnel,omitempty"`
	OnSameLAN      bool                  `json:"onSameLan,omitempty"`
	LANOrigin      string                `json:"lanOrigin,omitempty"`
	LANHandoffURL  string                `json:"lanHandoffUrl,omitempty"`
	CanStream      bool                  `json:"canStream"`
	DirectPlayable bool                  `json:"directPlayable"`
	Ticket         string                `json:"ticket"`
	Video          *StreamVideoInfo      `json:"video,omitempty"`
	AudioTracks    []StreamAudioTrack    `json:"audioTracks"`
	Subtitles      []StreamSubtitleTrack `json:"subtitles"`
	Chapters       []StreamChapter       `json:"chapters"`
}

// StreamStatsResponse is the /api/v1/stream/stats reply reporting live
// server-side read-ahead buffer fill and mux throughput for an active session.
type StreamStatsResponse struct {
	SessionID            string  `json:"sessionId"`
	Kind                 string  `json:"kind"` // "pipe" or "hls"
	Mode                 string  `json:"mode"`
	ServerBufferedBytes  int64   `json:"serverBufferedBytes"`
	ServerBufferCapBytes int64   `json:"serverBufferCapBytes"`
	MuxedBytes           int64   `json:"muxedBytes"`
	SentBytes            int64   `json:"sentBytes"`
	MuxRateBps           int64   `json:"muxRateBps"`
	AheadSegments        int     `json:"aheadSegments,omitempty"`
	AheadSec             float64 `json:"aheadSec,omitempty"`
	Paused               bool    `json:"paused,omitempty"`
	EOF                  bool    `json:"eof"`
	Active               bool    `json:"active"`
	UptimeSec            float64 `json:"uptimeSec"`
}

type pipeChunk struct {
	data []byte
}

type pipeSession struct {
	id             string
	itemID         string
	mode           string
	startedAt      time.Time
	muxedBytes     atomic.Int64
	sentBytes      atomic.Int64
	queuedBytes    atomic.Int64
	eof            atomic.Bool
	closed         atomic.Bool
	finishedUnixNs atomic.Int64
}

// ---- ffprobe data model -------------------------------------------------

type probeResult struct {
	Streams  []probeStream  `json:"streams"`
	Format   probeFormat    `json:"format"`
	Chapters []probeChapter `json:"chapters"`
}

type probeFormat struct {
	Duration string `json:"duration"`
}

type probeChapter struct {
	StartTime string            `json:"start_time"`
	EndTime   string            `json:"end_time"`
	Tags      map[string]string `json:"tags"`
}

type probeStream struct {
	Index          int               `json:"index"`
	CodecType      string            `json:"codec_type"`
	CodecName      string            `json:"codec_name"`
	Profile        string            `json:"profile"`
	Width          int               `json:"width"`
	Height         int               `json:"height"`
	PixFmt         string            `json:"pix_fmt"`
	ColorTransfer  string            `json:"color_transfer"`
	ColorPrimaries string            `json:"color_primaries"`
	AvgFrameRate   string            `json:"avg_frame_rate"`
	RFrameRate     string            `json:"r_frame_rate"`
	Channels       int               `json:"channels"`
	ChannelLayout  string            `json:"channel_layout"`
	Disposition    probeDisposition  `json:"disposition"`
	Tags           probeStreamTags   `json:"tags"`
	SideDataList   []probeSideData   `json:"side_data_list"`
}

type probeDisposition struct {
	Default int `json:"default"`
	Forced  int `json:"forced"`
}

type probeStreamTags struct {
	Language string `json:"language"`
	Title    string `json:"title"`
}

type probeSideData struct {
	SideDataType string `json:"side_data_type"`
	DVProfile    int    `json:"dv_profile"`
}

func (p *probeResult) video() *probeStream {
	for i := range p.Streams {
		st := &p.Streams[i]
		if st.CodecType == "video" && st.CodecName != "mjpeg" && st.CodecName != "png" {
			return st
		}
	}
	return nil
}

func (p *probeResult) durationSec() float64 {
	if d, err := strconv.ParseFloat(p.Format.Duration, 64); err == nil && d > 0 {
		return d
	}
	return 0
}

func (st *probeStream) is10Bit() bool {
	pf := strings.ToLower(st.PixFmt)
	return strings.Contains(pf, "10le") || strings.Contains(pf, "10be") || strings.Contains(pf, "p010")
}

func (st *probeStream) isHDR() bool {
	ct := strings.ToLower(st.ColorTransfer)
	cp := strings.ToLower(st.ColorPrimaries)
	return ct == "smpte2084" || ct == "arib-std-b67" || cp == "bt2020"
}

func (st *probeStream) dolbyVisionProfile() int {
	for _, sd := range st.SideDataList {
		if sd.DVProfile > 0 {
			return sd.DVProfile
		}
	}
	return 0
}

func (st *probeStream) frameRate() float64 {
	for _, raw := range []string{st.AvgFrameRate, st.RFrameRate} {
		numStr, denStr, ok := strings.Cut(raw, "/")
		if !ok {
			continue
		}
		num, err1 := strconv.ParseFloat(numStr, 64)
		den, err2 := strconv.ParseFloat(denStr, 64)
		if err1 == nil && err2 == nil && num > 0 && den > 0 {
			fps := num / den
			if fps > 1 && fps < 240 {
				return float64(int(fps*1000+0.5)) / 1000
			}
		}
	}
	return 0
}

// ---- Stream runtime state -----------------------------------------------

type cachedProbe struct {
	key  string
	info *probeResult
}

type hlsSession struct {
	id         string
	itemID     string
	dir        string
	mode       string
	cmd        *exec.Cmd
	cancel     context.CancelFunc
	mu         sync.Mutex
	lastAccess time.Time
	lastSeg    int
	paused     bool
	done       bool
}

type streamRuntime struct {
	mu           sync.Mutex
	secret       [32]byte
	probes       map[string]cachedProbe
	probeOrder   []string
	transcodeSem chan struct{}
	hlsSessions  map[string]*hlsSession
	pipeSessions map[string]*pipeSession
	reaperOnce   sync.Once
}

func (s *Server) streamState() *streamRuntime {
	s.streamInitOnce.Do(func() {
		st := &streamRuntime{
			probes:       make(map[string]cachedProbe),
			transcodeSem: make(chan struct{}, 2),
			hlsSessions:  make(map[string]*hlsSession),
			pipeSessions: make(map[string]*pipeSession),
		}
		if _, err := rand.Read(st.secret[:]); err != nil {
			copy(st.secret[:], []byte("prism-fallback-ephemeral-secret!"))
		}
		s.stream = st
	})
	return s.stream
}

func hasFFmpegTools() bool {
	_, err1 := exec.LookPath("ffmpeg")
	_, err2 := exec.LookPath("ffprobe")
	return err1 == nil && err2 == nil
}

func (s *Server) mintStreamTicket(itemID string, ttl time.Duration) string {
	st := s.streamState()
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	mac := hmac.New(sha256.New, st.secret[:])
	mac.Write([]byte(exp))
	mac.Write([]byte("|"))
	mac.Write([]byte(itemID))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return exp + "." + sig
}

func (s *Server) verifyStreamTicket(itemID, ticket string) bool {
	if itemID == "" || ticket == "" {
		return false
	}
	expStr, sigStr, ok := strings.Cut(ticket, ".")
	if !ok || expStr == "" || sigStr == "" {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(sigStr)
	if err != nil {
		return false
	}
	st := s.streamState()
	mac := hmac.New(sha256.New, st.secret[:])
	mac.Write([]byte(expStr))
	mac.Write([]byte("|"))
	mac.Write([]byte(itemID))
	return hmac.Equal(gotSig, mac.Sum(nil))
}

func (s *Server) authorizedForStream(r *http.Request, itemID string) bool {
	if tok := r.URL.Query().Get("ticket"); tok != "" && s.verifyStreamTicket(itemID, tok) {
		return true
	}
	return s.authorized(r)
}

func extractStreamID(r *http.Request) string {
	q := r.URL.Query()
	if id := strings.TrimSpace(q.Get("id")); validID(id) {
		return id
	}
	if id, ok := IDFromKey(strings.TrimSpace(q.Get("key"))); ok {
		return id
	}
	return ""
}

func (s *Server) handleStreamRoutes(w http.ResponseWriter, r *http.Request, cleanPath string) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Plex-Token, Authorization")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, DELETE, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	switch {
	case cleanPath == "/api/v1/stream/info":
		s.handleStreamInfo(w, r)
	case cleanPath == "/api/v1/stream/stats":
		s.handleStreamStats(w, r)
	case cleanPath == "/api/v1/stream/raw":
		s.handleStreamRaw(w, r)
	case cleanPath == "/api/v1/stream/subs":
		s.handleStreamSubs(w, r)
	case cleanPath == "/api/v1/stream":
		s.handleStreamPipe(w, r)
	case cleanPath == "/api/v1/stream/hls":
		s.handleStreamHLSControl(w, r)
	case strings.HasPrefix(cleanPath, "/api/v1/stream/hls/"):
		s.handleStreamHLSAsset(w, r, cleanPath)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}
}

func (s *Server) probeItemCached(ctx context.Context, itemID, localPath string, stInfo os.FileInfo) (*probeResult, error) {
	rt := s.streamState()
	cacheKey := fmt.Sprintf("%s|%d|%d", itemID, stInfo.Size(), stInfo.ModTime().UnixNano())
	rt.mu.Lock()
	if hit, ok := rt.probes[itemID]; ok && hit.key == cacheKey && hit.info != nil {
		rt.mu.Unlock()
		return hit.info, nil
	}
	rt.mu.Unlock()

	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, "ffprobe",
		"-v", "error",
		"-analyzeduration", "10M",
		"-probesize", "10M",
		"-print_format", "json",
		"-show_streams",
		"-show_format",
		"-show_chapters",
		localPath,
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var parsed probeResult
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, err
	}

	rt.mu.Lock()
	if _, existed := rt.probes[itemID]; !existed {
		if len(rt.probeOrder) >= streamProbeCacheMax {
			evict := rt.probeOrder[0]
			rt.probeOrder = rt.probeOrder[1:]
			delete(rt.probes, evict)
		}
		rt.probeOrder = append(rt.probeOrder, itemID)
	}
	rt.probes[itemID] = cachedProbe{key: cacheKey, info: &parsed}
	rt.mu.Unlock()
	return &parsed, nil
}

func containerExt(fi FileInfo) string {
	name := fi.Path
	if name == "" {
		name = fi.Rclone
	}
	return strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
}

func (s *Server) handleStreamInfo(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !allowMethods(w, r, http.MethodGet) {
		return
	}
	itemID := extractStreamID(r)
	if itemID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing id"})
		return
	}
	fi, ok := s.res.Lookup(itemID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}

	ext := containerExt(fi)
	browserContainer := ext == "mp4" || ext == "m4v" || ext == "mov" || ext == "webm"
	sidecars := s.sidecars(r.Context(), fi)
	subs := make([]StreamSubtitleTrack, 0, len(sidecars))
	for i, sc := range sidecars {
		lang := normalizeLangCode(sc.Language)
		label := displayLanguage(lang)
		if label == "" {
			label = sc.Name
		}
		var flags []string
		if sc.Forced {
			flags = append(flags, "Forced")
		}
		if sc.SDH {
			flags = append(flags, "SDH")
		}
		if len(flags) > 0 {
			label += " (" + strings.Join(flags, ", ") + ")"
		}
		subs = append(subs, StreamSubtitleTrack{
			ID:           fmt.Sprintf("side:%d", i),
			Source:       "sidecar",
			SidecarIndex: i,
			Codec:        sc.Codec,
			Language:     lang,
			Label:        label,
			Forced:       sc.Forced,
			Default:      i == 0 && !sc.Forced,
		})
	}

	viaTunnel := isProxiedRequest(r)
	onSameLAN := viaTunnel && clientOnSameLAN(r)
	lanHandoffURL := ""
	if viaTunnel {
		next := "/player?id=" + url.QueryEscape(itemID)
		if tRaw := strings.TrimSpace(r.URL.Query().Get("t")); tRaw != "" {
			if tSec, err := strconv.Atoi(tRaw); err == nil && tSec > 0 {
				next += "&t=" + strconv.Itoa(tSec)
			}
		}
		lanHandoffURL = buildPrismLANHandoffURL(next)
	}
	resp := StreamInfoResponse{
		ID:             itemID,
		Title:          fi.Title,
		Container:      ext,
		Size:           fi.Size,
		Duration:       float64(fi.Duration) / 1000.0,
		ServerBufferMB: pipeBufferCapBytes >> 20,
		ViaTunnel:      viaTunnel,
		OnSameLAN:      onSameLAN,
		LANOrigin:      preferredPrismLANOrigin(),
		LANHandoffURL:  lanHandoffURL,
		Ticket:         s.mintStreamTicket(itemID, streamTicketTTL),
		AudioTracks:    []StreamAudioTrack{},
		Subtitles:      subs,
		Chapters:       []StreamChapter{},
	}

	diskStat, statErr := os.Stat(fi.Path)
	onDisk := statErr == nil && !diskStat.IsDir()
	if onDisk && diskStat.Size() > 0 {
		resp.Size = diskStat.Size()
	}
	hasFF := hasFFmpegTools() && onDisk
	resp.CanStream = hasFF
	if !hasFF {
		if resp.Duration > 0 && resp.Size > 0 {
			resp.BitrateBps = int64(float64(resp.Size*8) / resp.Duration)
		}
		resp.DirectPlayable = browserContainer && (onDisk || (fi.Rclone != "" && s.rclone.available()))
		writeJSON(w, http.StatusOK, resp)
		return
	}

	info, err := s.probeItemCached(r.Context(), itemID, fi.Path, diskStat)
	if err != nil {
		resp.DirectPlayable = browserContainer
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if d := info.durationSec(); d > 0 {
		resp.Duration = d
	}
	if resp.Duration > 0 && resp.Size > 0 {
		resp.BitrateBps = int64(float64(resp.Size*8) / resp.Duration)
	}
	if v := info.video(); v != nil {
		dv := v.dolbyVisionProfile()
		tenBit := v.is10Bit() || v.isHDR()
		resp.Video = &StreamVideoInfo{
			Codec:              v.CodecName,
			Profile:            v.Profile,
			Width:              v.Width,
			Height:             v.Height,
			FPS:                v.frameRate(),
			HDR:                v.isHDR() || dv > 0,
			TenBit:             tenBit,
			DolbyVisionProfile: dv,
			MimeCodecs:         mimeCodecsForVideo(v, ext),
		}
	}

	audioOrd := 0
	defaultAudioNative := true
	sawDefaultAudio := false
	for _, st := range info.Streams {
		if st.CodecType != "audio" {
			continue
		}
		native := isBrowserNativeAudio(st.CodecName, ext, st.Channels)
		isDef := st.Disposition.Default == 1
		if isDef || !sawDefaultAudio {
			defaultAudioNative = native
			if isDef {
				sawDefaultAudio = true
			}
		}
		resp.AudioTracks = append(resp.AudioTracks, StreamAudioTrack{
			Ordinal:       audioOrd,
			StreamIndex:   st.Index,
			Codec:         st.CodecName,
			Channels:      st.Channels,
			Layout:        st.ChannelLayout,
			Language:      normalizeLangCode(st.Tags.Language),
			Label:         formatAudioLabel(st, audioOrd),
			Default:       isDef,
			BrowserNative: native,
		})
		audioOrd++
	}

	hasSidecar := len(resp.Subtitles) > 0
	subOrd := 0
	for _, st := range info.Streams {
		if st.CodecType != "subtitle" || !isTextSubtitleCodec(st.CodecName) {
			continue
		}
		forced := st.Disposition.Forced == 1 || strings.Contains(strings.ToLower(st.Tags.Title), "forced")
		lang := normalizeLangCode(st.Tags.Language)
		resp.Subtitles = append(resp.Subtitles, StreamSubtitleTrack{
			ID:           fmt.Sprintf("emb:%d", st.Index),
			Source:       "embedded",
			StreamIndex:  st.Index,
			SidecarIndex: -1,
			Codec:        st.CodecName,
			Language:     lang,
			Label:        formatSubtitleLabel(st, subOrd, forced),
			Forced:       forced,
			Default:      !hasSidecar && st.Disposition.Default == 1,
		})
		subOrd++
	}

	for i, ch := range info.Chapters {
		start, err1 := strconv.ParseFloat(ch.StartTime, 64)
		end, err2 := strconv.ParseFloat(ch.EndTime, 64)
		if err1 != nil || err2 != nil || end <= start {
			continue
		}
		title := ""
		for k, val := range ch.Tags {
			if strings.EqualFold(k, "title") {
				title = strings.TrimSpace(val)
				break
			}
		}
		if title == "" {
			title = fmt.Sprintf("Chapter %d", i+1)
		}
		resp.Chapters = append(resp.Chapters, StreamChapter{
			Start: start,
			End:   end,
			Title: title,
		})
	}

	resp.DirectPlayable = browserContainer &&
		resp.Video != nil &&
		resp.Video.MimeCodecs != "" &&
		(len(resp.AudioTracks) == 0 || defaultAudioNative)

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleStreamRaw(w http.ResponseWriter, r *http.Request) {
	itemID := extractStreamID(r)
	if itemID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing id"})
		return
	}
	if !s.authorizedForStream(r, itemID) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	s.handleFile(w, r, itemID)
}

type streamPlanParams struct {
	start  float64
	mode   string
	height int
	audio  int
	copyTS bool
}

func parseStreamPlanParams(r *http.Request) streamPlanParams {
	q := r.URL.Query()
	start, _ := strconv.ParseFloat(q.Get("start"), 64)
	if start < 0 {
		start = 0
	}
	mode := q.Get("mode")
	if mode != "transcode" {
		mode = "remux"
	}
	height, _ := strconv.Atoi(q.Get("height"))
	if height < 0 {
		height = 0
	}
	audio := -1
	if raw := q.Get("audio"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			audio = n
		}
	}
	return streamPlanParams{
		start:  start,
		mode:   mode,
		height: height,
		audio:  audio,
		copyTS: q.Get("ts") == "copy",
	}
}

func buildLiveStreamArgs(localPath string, info *probeResult, p streamPlanParams) ([]string, string, error) {
	v := info.video()
	if v == nil {
		return nil, "", fmt.Errorf("no video stream")
	}

	var audioStreams []probeStream
	defaultAudioOrd := 0
	for _, st := range info.Streams {
		if st.CodecType == "audio" {
			if st.Disposition.Default == 1 && defaultAudioOrd == 0 {
				defaultAudioOrd = len(audioStreams)
			}
			audioStreams = append(audioStreams, st)
		}
	}
	var chosenAudio *probeStream
	if len(audioStreams) > 0 {
		ord := p.audio
		if ord < 0 || ord >= len(audioStreams) {
			ord = defaultAudioOrd
		}
		chosenAudio = &audioStreams[ord]
	}

	effectiveMode := p.mode
	if !canRemuxVideoToMP4(v) || (p.height > 0 && p.height < v.Height) {
		effectiveMode = "transcode"
	}

	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	if p.start > 0.05 {
		if effectiveMode == "remux" {
			args = append(args, "-noaccurate_seek")
		}
		args = append(args, "-ss", strconv.FormatFloat(p.start, 'f', 3, 64))
	}
	if p.copyTS {
		// Preserve exact source timestamps anchored to 0 so MSE can seamlessly
		// splice continuation fetches into the same SourceBuffer after proxy or
		// network resets with zero playback interruption.
		args = append(args, "-i", localPath, "-copyts", "-start_at_zero")
	} else {
		args = append(args, "-i", localPath, "-avoid_negative_ts", "make_zero")
	}
	args = append(args, "-map", fmt.Sprintf("0:%d", v.Index))
	if chosenAudio != nil {
		args = append(args, "-map", fmt.Sprintf("0:%d", chosenAudio.Index))
	}
	args = append(args, "-sn", "-dn")

	if effectiveMode == "remux" {
		args = append(args, "-c:v", "copy")
		if v.CodecName == "hevc" {
			if v.dolbyVisionProfile() == 5 {
				args = append(args, "-tag:v", "dvh1", "-strict", "unofficial")
			} else {
				args = append(args, "-tag:v", "hvc1")
			}
		}
	} else {
		args = append(args, buildLiveH264VideoArgs(v, p.height)...)
	}

	if chosenAudio != nil {
		if chosenAudio.CodecName == "aac" && chosenAudio.Channels > 0 && chosenAudio.Channels <= 2 {
			args = append(args, "-c:a", "copy")
		} else {
			args = append(args, "-c:a", "aac", "-b:a", "256k", "-ac", "2", "-af", "aresample=async=1")
		}
	}
	args = append(args, "-max_muxing_queue_size", "4096")
	return args, effectiveMode, nil
}

func (s *Server) handleStreamPipe(w http.ResponseWriter, r *http.Request) {
	itemID := extractStreamID(r)
	if itemID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing id"})
		return
	}
	if !s.authorizedForStream(r, itemID) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	if !hasFFmpegTools() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ffmpeg is not installed"})
		return
	}
	fi, ok := s.res.Lookup(itemID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	diskStat, err := os.Stat(fi.Path)
	if err != nil || diskStat.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "media file is not mounted locally"})
		return
	}

	info, err := s.probeItemCached(r.Context(), itemID, fi.Path, diskStat)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not inspect media file"})
		return
	}
	params := parseStreamPlanParams(r)
	baseArgs, effectiveMode, err := buildLiveStreamArgs(fi.Path, info, params)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("X-Stream-Mode", effectiveMode)
		if params.copyTS {
			w.Header().Set("X-Stream-Timebase", "copy")
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	if effectiveMode == "transcode" {
		rt := s.streamState()
		select {
		case rt.transcodeSem <- struct{}{}:
			defer func() { <-rt.transcodeSem }()
		case <-r.Context().Done():
			return
		}
	}

	ffArgs := append(baseArgs, "-movflags", "frag_keyframe+delay_moov+default_base_moof", "-f", "mp4", "pipe:1")
	cmd := exec.CommandContext(r.Context(), "ffmpeg", ffArgs...)
	stderr := &tailBuffer{max: 16 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to open stream pipe"})
		return
	}
	if err := cmd.Start(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to start ffmpeg"})
		return
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	buf := make([]byte, 64<<10)
	n, readErr := stdout.Read(buf)
	if n == 0 {
		_ = cmd.Wait()
		if r.Context().Err() != nil {
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "stream failed to initialize"})
		return
	}

	sid := sanitizeStreamSessionID(r.URL.Query().Get("sid"))
	if sid == "" {
		var sb [10]byte
		_, _ = rand.Read(sb[:])
		sid = hex.EncodeToString(sb[:])
	}
	sess := s.registerPipeSession(sid, itemID, effectiveMode)

	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Stream-Mode", effectiveMode)
	w.Header().Set("X-Stream-Session", sid)
	if params.copyTS {
		w.Header().Set("X-Stream-Timebase", "copy")
	}
	w.WriteHeader(http.StatusOK)

	sess.muxedBytes.Add(int64(n))
	if _, err := w.Write(buf[:n]); err != nil {
		s.finishPipeSession(sess)
		return
	}
	sess.sentBytes.Add(int64(n))
	fl, canFlush := w.(http.Flusher)
	if canFlush {
		fl.Flush()
	}
	if readErr != nil {
		if errors.Is(readErr, io.EOF) {
			sess.eof.Store(true)
		}
		s.finishPipeSession(sess)
		return
	}

	pipeCtx, cancelPipe := context.WithCancel(r.Context())
	ch := make(chan pipeChunk, pipeMaxChunks)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(ch)
		for {
			chunkBuf := make([]byte, pipeChunkBytes)
			rn, rerr := stdout.Read(chunkBuf)
			if rn > 0 {
				clen := int64(rn)
				sess.muxedBytes.Add(clen)
				sess.queuedBytes.Add(clen)
				select {
				case ch <- pipeChunk{data: chunkBuf[:rn]}:
				case <-pipeCtx.Done():
					sess.queuedBytes.Add(-clen)
					return
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					sess.eof.Store(true)
				}
				return
			}
		}
	}()

	var unflushed int64
	for pkt := range ch {
		clen := int64(len(pkt.data))
		sess.queuedBytes.Add(-clen)
		if _, werr := w.Write(pkt.data); werr != nil {
			break
		}
		sess.sentBytes.Add(clen)
		unflushed += clen
		if canFlush && (unflushed >= pipeFlushBytes || len(ch) == 0) {
			fl.Flush()
			unflushed = 0
		}
	}
	if canFlush && unflushed > 0 {
		fl.Flush()
	}
	cancelPipe()
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	<-readerDone
	s.finishPipeSession(sess)
}

func preferredPrismLANOrigin() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	best := ""
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP.To4() == nil {
				continue
			}
			ip := ipNet.IP.String()
			if strings.HasPrefix(ip, "192.168.") || strings.HasPrefix(ip, "10.") {
				return "http://" + ip + DefaultListen
			}
			if best == "" && !strings.HasPrefix(ip, "172.17.") && !strings.HasPrefix(ip, "169.254.") {
				best = ip
			}
		}
	}
	if best == "" {
		return ""
	}
	return "http://" + best + DefaultListen
}

func sanitizeStreamSessionID(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) < 6 || len(raw) > 48 {
		return ""
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return ""
		}
	}
	return raw
}

func (s *Server) registerPipeSession(sid, itemID, mode string) *pipeSession {
	rt := s.streamState()
	now := time.Now()
	sess := &pipeSession{
		id:        sid,
		itemID:    itemID,
		mode:      mode,
		startedAt: now,
	}
	rt.mu.Lock()
	for id, old := range rt.pipeSessions {
		if old.closed.Load() {
			fin := old.finishedUnixNs.Load()
			if fin > 0 && now.Sub(time.Unix(0, fin)) > pipeStatsRetention {
				delete(rt.pipeSessions, id)
			}
		}
	}
	if len(rt.pipeSessions) >= pipeMaxSavedSessions {
		for id, old := range rt.pipeSessions {
			if old.closed.Load() {
				delete(rt.pipeSessions, id)
				if len(rt.pipeSessions) < pipeMaxSavedSessions {
					break
				}
			}
		}
	}
	rt.pipeSessions[sid] = sess
	rt.mu.Unlock()
	return sess
}

func (s *Server) finishPipeSession(sess *pipeSession) {
	if sess == nil {
		return
	}
	sess.queuedBytes.Store(0)
	sess.finishedUnixNs.Store(time.Now().UnixNano())
	sess.closed.Store(true)
}

func (s *Server) handleStreamStats(w http.ResponseWriter, r *http.Request) {
	if !allowMethods(w, r, http.MethodGet) {
		return
	}
	sid := sanitizeStreamSessionID(r.URL.Query().Get("sid"))
	if sid == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing sid"})
		return
	}

	rt := s.streamState()
	rt.mu.Lock()
	ps := rt.pipeSessions[sid]
	hs := rt.hlsSessions[sid]
	rt.mu.Unlock()

	if ps != nil {
		if !s.authorizedForStream(r, ps.itemID) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		closed := ps.closed.Load()
		endTime := time.Now()
		if closed {
			if fin := ps.finishedUnixNs.Load(); fin > 0 {
				endTime = time.Unix(0, fin)
			}
		}
		uptime := endTime.Sub(ps.startedAt).Seconds()
		muxed := ps.muxedBytes.Load()
		var muxRate int64
		if uptime > 0.05 {
			muxRate = int64(float64(muxed*8) / uptime)
		}
		writeJSON(w, http.StatusOK, StreamStatsResponse{
			SessionID:            ps.id,
			Kind:                 "pipe",
			Mode:                 ps.mode,
			ServerBufferedBytes:  max(0, ps.queuedBytes.Load()),
			ServerBufferCapBytes: pipeBufferCapBytes,
			MuxedBytes:           muxed,
			SentBytes:            ps.sentBytes.Load(),
			MuxRateBps:           muxRate,
			EOF:                  ps.eof.Load(),
			Active:               !closed,
			UptimeSec:            uptime,
		})
		return
	}

	if hs != nil {
		if !s.authorizedForStream(r, hs.itemID) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		hs.mu.Lock()
		lastSeg := hs.lastSeg
		paused := hs.paused
		done := hs.done
		mode := hs.mode
		dir := hs.dir
		hs.mu.Unlock()

		var aheadBytes int64
		var totalBytes int64
		maxSeg := lastSeg
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				m := hlsSegIndexPattern.FindStringSubmatch(e.Name())
				if m == nil {
					continue
				}
				idx, _ := strconv.Atoi(m[1])
				if idx > maxSeg {
					maxSeg = idx
				}
				if fi, err := e.Info(); err == nil {
					totalBytes += fi.Size()
					if idx >= lastSeg {
						aheadBytes += fi.Size()
					}
				}
			}
		}
		aheadSegs := max(0, maxSeg-lastSeg)
		writeJSON(w, http.StatusOK, StreamStatsResponse{
			SessionID:            hs.id,
			Kind:                 "hls",
			Mode:                 mode,
			ServerBufferedBytes:  aheadBytes,
			ServerBufferCapBytes: pipeBufferCapBytes,
			MuxedBytes:           totalBytes,
			AheadSegments:        aheadSegs,
			AheadSec:             float64(aheadSegs * 4),
			Paused:               paused,
			EOF:                  done,
			Active:               !done,
		})
		return
	}

	writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
}

// ---- Safari / iOS fMP4 HLS sessions -------------------------------------

type hlsStartRequest struct {
	ID          string  `json:"id"`
	Ticket      string  `json:"ticket,omitempty"`
	Start       float64 `json:"start"`
	Mode        string  `json:"mode,omitempty"`
	Height      int     `json:"height,omitempty"`
	Audio       int     `json:"audio"`
	PrevSession string  `json:"prevSession,omitempty"`
}

type hlsStartResponse struct {
	SessionID   string `json:"sessionId"`
	PlaylistURL string `json:"playlistUrl"`
	Mode        string `json:"mode"`
}

var hlsSegIndexPattern = regexp.MustCompile(`^seg(\d+)\.m4s$`)

func (s *Server) ensureHLSReaper() {
	rt := s.streamState()
	rt.reaperOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(hlsReapEvery)
			defer ticker.Stop()
			for range ticker.C {
				s.reapHLSSessions()
			}
		}()
	})
}

func (s *Server) reapHLSSessions() {
	rt := s.streamState()
	now := time.Now()
	var expired []*hlsSession
	rt.mu.Lock()
	for id, sess := range rt.hlsSessions {
		sess.mu.Lock()
		idle := now.Sub(sess.lastAccess) > hlsIdleTTL
		lastSeg := sess.lastSeg
		paused := sess.paused
		done := sess.done
		sess.mu.Unlock()
		if idle {
			delete(rt.hlsSessions, id)
			expired = append(expired, sess)
			continue
		}
		if !done && !paused {
			s.throttleHLSSession(sess, lastSeg)
		}
	}
	rt.mu.Unlock()
	for _, sess := range expired {
		stopHLSSession(sess)
	}
}

func (s *Server) throttleHLSSession(sess *hlsSession, lastSeg int) {
	entries, err := os.ReadDir(sess.dir)
	if err != nil {
		return
	}
	maxSeg := -1
	for _, e := range entries {
		m := hlsSegIndexPattern.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		idx, _ := strconv.Atoi(m[1])
		if idx > maxSeg {
			maxSeg = idx
		}
		if idx < lastSeg-hlsRetainBehindSegs {
			_ = os.Remove(filepath.Join(sess.dir, e.Name()))
		}
	}
	lead := maxSeg - lastSeg
	if lead > hlsMaxLeadSegments {
		sess.mu.Lock()
		if !sess.paused && !sess.done && pauseStreamProc(sess.cmd) {
			sess.paused = true
		}
		sess.mu.Unlock()
	} else if lead <= hlsMaxLeadSegments/2 {
		sess.mu.Lock()
		if sess.paused && !sess.done {
			resumeStreamProc(sess.cmd)
			sess.paused = false
		}
		sess.mu.Unlock()
	}
}

func stopHLSSession(sess *hlsSession) {
	if sess == nil {
		return
	}
	sess.mu.Lock()
	if sess.paused {
		resumeStreamProc(sess.cmd)
		sess.paused = false
	}
	sess.done = true
	cancel := sess.cancel
	dir := sess.dir
	sess.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if sess.cmd != nil && sess.cmd.Process != nil {
		_ = sess.cmd.Process.Kill()
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func (s *Server) removeHLSSession(id string) {
	if id == "" {
		return
	}
	rt := s.streamState()
	rt.mu.Lock()
	sess := rt.hlsSessions[id]
	delete(rt.hlsSessions, id)
	rt.mu.Unlock()
	if sess != nil {
		stopHLSSession(sess)
	}
}

func (s *Server) handleStreamHLSControl(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		sid := r.URL.Query().Get("sid")
		if sid != "" {
			rt := s.streamState()
			rt.mu.Lock()
			sess := rt.hlsSessions[sid]
			rt.mu.Unlock()
			if sess != nil && s.authorizedForStream(r, sess.itemID) {
				s.removeHLSSession(sid)
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if !hasFFmpegTools() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ffmpeg is not installed"})
		return
	}

	var req hlsStartRequest
	req.Audio = -1
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid HLS request"})
		return
	}
	itemID := strings.TrimSpace(req.ID)
	if id, ok := IDFromKey(itemID); ok {
		itemID = id
	}
	if !validID(itemID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	if req.Ticket != "" && s.verifyStreamTicket(itemID, req.Ticket) {
		// Ticket authenticated
	} else if !s.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	if req.PrevSession != "" {
		s.removeHLSSession(req.PrevSession)
	}

	fi, ok := s.res.Lookup(itemID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	diskStat, err := os.Stat(fi.Path)
	if err != nil || diskStat.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "media file is not mounted locally"})
		return
	}
	info, err := s.probeItemCached(r.Context(), itemID, fi.Path, diskStat)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not inspect media file"})
		return
	}
	mode := req.Mode
	if mode != "transcode" {
		mode = "remux"
	}
	startSec := req.Start
	if startSec < 0 {
		startSec = 0
	}
	height := req.Height
	if height < 0 {
		height = 0
	}
	baseArgs, effectiveMode, err := buildLiveStreamArgs(fi.Path, info, streamPlanParams{
		start:  startSec,
		mode:   mode,
		height: height,
		audio:  req.Audio,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	tmpDir, err := os.MkdirTemp("", "prism-hls-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to allocate stream buffer"})
		return
	}
	var sidBytes [12]byte
	_, _ = rand.Read(sidBytes[:])
	sid := hex.EncodeToString(sidBytes[:])

	ctx, cancel := context.WithCancel(context.Background())
	var ffArgs []string
	if rr := hlsFallbackReadrateArgs(); len(rr) > 0 {
		inserted := false
		for _, a := range baseArgs {
			if !inserted && a == "-i" {
				ffArgs = append(ffArgs, rr...)
				inserted = true
			}
			ffArgs = append(ffArgs, a)
		}
	} else {
		ffArgs = append(ffArgs, baseArgs...)
	}

	playlistPath := filepath.Join(tmpDir, "stream.m3u8")
	segPattern := filepath.Join(tmpDir, "seg%05d.m4s")
	ffArgs = append(ffArgs,
		"-f", "hls",
		"-hls_time", "4",
		"-hls_list_size", "0",
		"-hls_playlist_type", "event",
		"-hls_segment_type", "fmp4",
		"-hls_fmp4_init_filename", "init.mp4",
		"-hls_flags", "independent_segments+append_list+temp_file",
		"-hls_segment_filename", segPattern,
		playlistPath,
	)

	cmd := exec.CommandContext(ctx, "ffmpeg", ffArgs...)
	cmd.Dir = tmpDir
	stderr := &tailBuffer{max: 16 << 10}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		cancel()
		_ = os.RemoveAll(tmpDir)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to start HLS stream"})
		return
	}

	sess := &hlsSession{
		id:         sid,
		itemID:     itemID,
		dir:        tmpDir,
		mode:       effectiveMode,
		cmd:        cmd,
		cancel:     cancel,
		lastAccess: time.Now(),
	}

	waitDone := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		sess.mu.Lock()
		sess.done = true
		sess.paused = false
		sess.mu.Unlock()
		waitDone <- err
	}()

	hasSegment := func() bool {
		data, err := os.ReadFile(playlistPath)
		return err == nil && bytes.Contains(data, []byte(".m4s"))
	}
	deadline := time.Now().Add(25 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if hasSegment() {
			ready = true
			break
		}
		select {
		case <-waitDone:
			if hasSegment() {
				ready = true
				break
			}
			stopHLSSession(sess)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "HLS stream failed to initialize"})
			return
		case <-r.Context().Done():
			stopHLSSession(sess)
			return
		case <-time.After(60 * time.Millisecond):
		}
		if ready {
			break
		}
	}
	if !ready {
		stopHLSSession(sess)
		writeJSON(w, http.StatusGatewayTimeout, map[string]string{"error": "timed out preparing stream"})
		return
	}

	rt := s.streamState()
	var evict *hlsSession
	rt.mu.Lock()
	if len(rt.hlsSessions) >= hlsMaxActiveSessions {
		var oldestID string
		var oldestAt time.Time
		for id, cur := range rt.hlsSessions {
			cur.mu.Lock()
			at := cur.lastAccess
			cur.mu.Unlock()
			if oldestID == "" || at.Before(oldestAt) {
				oldestID, oldestAt = id, at
			}
		}
		if oldestID != "" {
			evict = rt.hlsSessions[oldestID]
			delete(rt.hlsSessions, oldestID)
		}
	}
	rt.hlsSessions[sid] = sess
	rt.mu.Unlock()
	if evict != nil {
		stopHLSSession(evict)
	}
	s.ensureHLSReaper()

	ticket := req.Ticket
	if ticket == "" || !s.verifyStreamTicket(itemID, ticket) {
		ticket = s.mintStreamTicket(itemID, streamTicketTTL)
	}
	writeJSON(w, http.StatusOK, hlsStartResponse{
		SessionID:   sid,
		PlaylistURL: fmt.Sprintf("/api/v1/stream/hls/%s/stream.m3u8?ticket=%s", sid, ticket),
		Mode:        effectiveMode,
	})
}

func (s *Server) handleStreamHLSAsset(w http.ResponseWriter, r *http.Request, cleanPath string) {
	rest := strings.TrimPrefix(cleanPath, "/api/v1/stream/hls/")
	sid, asset, ok := strings.Cut(rest, "/")
	if !ok || sid == "" || asset == "" || strings.Contains(asset, "/") || strings.Contains(asset, "..") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	rt := s.streamState()
	rt.mu.Lock()
	sess := rt.hlsSessions[sid]
	rt.mu.Unlock()
	if sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "stream session expired"})
		return
	}
	if !s.authorizedForStream(r, sess.itemID) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}

	ticket := r.URL.Query().Get("ticket")
	sess.mu.Lock()
	sess.lastAccess = time.Now()
	if m := hlsSegIndexPattern.FindStringSubmatch(asset); m != nil {
		if idx, err := strconv.Atoi(m[1]); err == nil && idx > sess.lastSeg {
			sess.lastSeg = idx
		}
	}
	lastSeg := sess.lastSeg
	sess.mu.Unlock()

	fullPath := filepath.Join(sess.dir, asset)
	switch {
	case asset == "stream.m3u8":
		s.throttleHLSSession(sess, lastSeg)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not ready"})
			return
		}
		body := rewriteHLSPlaylistTicket(string(data), ticket)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, body)
		}
	case asset == "init.mp4" || hlsSegIndexPattern.MatchString(asset):
		f, err := os.Open(fullPath)
		if err != nil {
			sess.mu.Lock()
			if sess.paused && !sess.done {
				resumeStreamProc(sess.cmd)
				sess.paused = false
			}
			sess.mu.Unlock()
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "segment not found"})
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "segment not found"})
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "private, max-age=60")
		http.ServeContent(w, r, asset, st.ModTime(), f)
		s.throttleHLSSession(sess, lastSeg)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown HLS asset"})
	}
}

// tailBuffer retains the last max bytes written to it so long-lived ffmpeg
// stderr pipes cannot grow unbounded in memory.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (tb *tailBuffer) Write(p []byte) (int, error) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if tb.max <= 0 {
		return len(p), nil
	}
	if len(p) >= tb.max {
		tb.buf = append(tb.buf[:0], p[len(p)-tb.max:]...)
		return len(p), nil
	}
	if over := len(tb.buf) + len(p) - tb.max; over > 0 {
		copy(tb.buf, tb.buf[over:])
		tb.buf = tb.buf[:len(tb.buf)-over]
	}
	tb.buf = append(tb.buf, p...)
	return len(p), nil
}

func (tb *tailBuffer) String() string {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return string(tb.buf)
}

func rewriteHLSPlaylistTicket(m3u8, ticket string) string {
	if ticket == "" {
		return m3u8
	}
	var out strings.Builder
	for _, line := range strings.Split(m3u8, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "#EXT-X-MAP:URI=\"init.mp4\""):
			out.WriteString(strings.Replace(line, "init.mp4", "init.mp4?ticket="+ticket, 1))
		case hlsSegIndexPattern.MatchString(trimmed):
			out.WriteString(trimmed + "?ticket=" + ticket)
		default:
			out.WriteString(line)
		}
		out.WriteByte('\n')
	}
	return strings.TrimRight(out.String(), "\n") + "\n"
}

// ---- Subtitles (embedded WebVTT + ticketed sidecars) --------------------

func (s *Server) handleStreamSubs(w http.ResponseWriter, r *http.Request) {
	itemID := extractStreamID(r)
	if itemID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing id"})
		return
	}
	if !s.authorizedForStream(r, itemID) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !allowMethods(w, r, http.MethodGet) {
		return
	}
	fi, ok := s.res.Lookup(itemID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}

	if rawSide := strings.TrimSpace(r.URL.Query().Get("sidecar")); rawSide != "" {
		idx, err := strconv.Atoi(rawSide)
		if err != nil || idx < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid sidecar index"})
			return
		}
		subs := s.sidecars(r.Context(), fi)
		if idx >= len(subs) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "subtitle not found"})
			return
		}
		sc := subs[idx]
		if (sc.Codec == "ass" || sc.Codec == "ssa") && sc.Local != "" && hasFFmpegTools() {
			ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-i", sc.Local, "-f", "webvtt", "pipe:1").Output(); err == nil && len(out) > 0 {
				w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
				w.Header().Set("Cache-Control", "private, no-cache")
				_, _ = w.Write(out)
				return
			}
		}
		var data []byte
		if sc.Local != "" {
			data, err = os.ReadFile(sc.Local)
		} else {
			ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
			defer cancel()
			data, err = exec.CommandContext(ctx, s.rclone.bin, "cat", sc.Remote).Output()
		}
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "subtitle unreadable"})
			return
		}
		ct := "text/plain; charset=utf-8"
		if sc.Codec == "vtt" {
			ct = "text/vtt; charset=utf-8"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "private, no-cache")
		_, _ = w.Write(data)
		return
	}

	if !hasFFmpegTools() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ffmpeg is not installed"})
		return
	}
	streamIdx, err := strconv.Atoi(r.URL.Query().Get("s"))
	if err != nil || streamIdx < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad subtitle stream index"})
		return
	}
	diskStat, err := os.Stat(fi.Path)
	if err != nil || diskStat.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "media file is not mounted locally"})
		return
	}
	info, err := s.probeItemCached(r.Context(), itemID, fi.Path, diskStat)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not inspect media file"})
		return
	}
	validSub := false
	for _, st := range info.Streams {
		if st.Index == streamIdx && st.CodecType == "subtitle" && isTextSubtitleCodec(st.CodecName) {
			validSub = true
			break
		}
	}
	if !validSub {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "embedded text subtitle track not found"})
		return
	}

	cachePath := prismSubCachePath(fi.Path, diskStat, streamIdx)
	if cachePath != "" {
		if cached, err := os.ReadFile(cachePath); err == nil && len(cached) > 0 {
			w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
			w.Header().Set("Cache-Control", "private, max-age=3600")
			_, _ = w.Write(cached)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error",
		"-i", fi.Path, "-map", fmt.Sprintf("0:%d", streamIdx), "-f", "webvtt", "pipe:1").Output()
	if err != nil || len(out) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to extract embedded subtitles"})
		return
	}
	if cachePath != "" {
		_ = os.MkdirAll(filepath.Dir(cachePath), 0o700)
		if tmp, err := os.CreateTemp(filepath.Dir(cachePath), ".sub-*"); err == nil {
			_, werr := tmp.Write(out)
			cerr := tmp.Close()
			if werr == nil && cerr == nil {
				_ = os.Rename(tmp.Name(), cachePath)
			} else {
				_ = os.Remove(tmp.Name())
			}
		}
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(out)
}

func prismSubCachePath(localPath string, fi os.FileInfo, streamIdx int) string {
	cacheRoot, err := os.UserCacheDir()
	if err != nil || cacheRoot == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%d", localPath, fi.Size(), fi.ModTime().UnixNano(), streamIdx)))
	return filepath.Join(cacheRoot, "goplexcli", "websubs", hex.EncodeToString(sum[:16])+".vtt")
}

// ---- Codec / encoder / label helpers ------------------------------------

var (
	liveCapOnce   sync.Once
	hasVT         bool
	hasQSVH264    bool
	hasX264       bool
	hasHDRTonemap bool
)

func detectLiveTranscodeCaps() {
	liveCapOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		encOut, _ := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-encoders").Output()
		encs := string(encOut)
		if runtime.GOOS == "darwin" && strings.Contains(encs, "h264_videotoolbox") {
			hasVT = true
		}
		if runtime.GOOS == "linux" && strings.Contains(encs, "h264_qsv") {
			if f, err := os.OpenFile("/dev/dri/renderD128", os.O_RDWR, 0); err == nil {
				_ = f.Close()
				hasQSVH264 = true
			}
		}
		hasX264 = strings.Contains(encs, "libx264")

		fctx, fcancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer fcancel()
		fltOut, _ := exec.CommandContext(fctx, "ffmpeg", "-hide_banner", "-filters").Output()
		flts := string(fltOut)
		hasHDRTonemap = strings.Contains(flts, " zscale ") && strings.Contains(flts, " tonemap ")
	})
}

func buildLiveH264VideoArgs(v *probeStream, reqHeight int) []string {
	detectLiveTranscodeCaps()
	targetH := v.Height
	if reqHeight > 0 && reqHeight < targetH {
		targetH = reqHeight
	} else if !hasVT && !hasQSVH264 && targetH > 1080 {
		targetH = 1080
	}

	var vf []string
	if targetH > 0 && targetH < v.Height {
		vf = append(vf, fmt.Sprintf("scale=-2:%d", targetH))
	}
	if v.isHDR() && hasHDRTonemap {
		vf = append(vf, "zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv")
	}
	vf = append(vf, "format=yuv420p")

	bitrate, bufsize := "8M", "16M"
	switch {
	case targetH <= 480:
		bitrate, bufsize = "2M", "4M"
	case targetH <= 720:
		bitrate, bufsize = "4500k", "9M"
	case targetH > 1080:
		bitrate, bufsize = "16M", "32M"
	}

	args := []string{"-vf", strings.Join(vf, ",")}
	switch {
	case hasVT:
		args = append(args, "-c:v", "h264_videotoolbox", "-b:v", bitrate, "-maxrate", bitrate, "-bufsize", bufsize,
			"-profile:v", "high", "-allow_sw", "1", "-realtime", "1", "-g", "48")
	case hasQSVH264:
		args = append(args, "-c:v", "h264_qsv", "-preset", "veryfast", "-b:v", bitrate, "-maxrate", bitrate,
			"-bufsize", bufsize, "-profile:v", "high", "-g", "48")
	case hasX264:
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "21",
			"-maxrate", bitrate, "-bufsize", bufsize, "-profile:v", "high", "-g", "48")
	default:
		args = append(args, "-c:v", "mpeg4", "-q:v", "4")
	}
	return args
}

func canRemuxVideoToMP4(v *probeStream) bool {
	if v == nil {
		return false
	}
	switch v.CodecName {
	case "h264":
		return !v.is10Bit()
	case "hevc", "av1", "vp9":
		return true
	}
	return false
}

func mimeCodecsForVideo(v *probeStream, ext string) string {
	if v == nil {
		return ""
	}
	tenBit := v.is10Bit() || v.isHDR()
	if ext == "webm" {
		switch v.CodecName {
		case "vp9":
			if tenBit {
				return `video/webm; codecs="vp09.02.41.10"`
			}
			return `video/webm; codecs="vp09.00.41.08"`
		case "vp8":
			return `video/webm; codecs="vp8"`
		case "av1":
			return `video/webm; codecs="av01.0.08M.08"`
		}
	}
	switch v.CodecName {
	case "h264":
		if tenBit {
			return ""
		}
		return `video/mp4; codecs="avc1.640028"`
	case "hevc":
		if v.dolbyVisionProfile() == 5 {
			return `video/mp4; codecs="dvh1.05.06"`
		}
		if tenBit {
			return `video/mp4; codecs="hvc1.2.4.L153.B0"`
		}
		return `video/mp4; codecs="hvc1.1.6.L120.90"`
	case "av1":
		if tenBit {
			return `video/mp4; codecs="av01.0.08M.10"`
		}
		return `video/mp4; codecs="av01.0.08M.08"`
	case "vp9":
		if tenBit {
			return `video/mp4; codecs="vp09.02.41.10"`
		}
		return `video/mp4; codecs="vp09.00.41.08"`
	}
	return ""
}

func isBrowserNativeAudio(codec, ext string, channels int) bool {
	if channels > 6 {
		return false
	}
	if ext == "webm" {
		return codec == "opus" || codec == "vorbis"
	}
	switch codec {
	case "aac", "mp3", "opus", "flac":
		return channels <= 2
	}
	return false
}

func isTextSubtitleCodec(codec string) bool {
	switch strings.ToLower(codec) {
	case "subrip", "srt", "ass", "ssa", "mov_text", "webvtt", "text":
		return true
	}
	return false
}

var iso3To2Lang = map[string]string{
	"eng": "en", "spa": "es", "fre": "fr", "fra": "fr", "ger": "de", "deu": "de",
	"ita": "it", "por": "pt", "jpn": "ja", "kor": "ko", "chi": "zh", "zho": "zh",
	"dut": "nl", "nld": "nl", "swe": "sv", "nor": "no", "nob": "no", "dan": "da",
	"fin": "fi", "rus": "ru", "pol": "pl", "tur": "tr", "ara": "ar", "heb": "he",
	"hin": "hi", "gre": "el", "ell": "el", "cze": "cs", "ces": "cs", "hun": "hu",
	"ukr": "uk", "rum": "ro", "ron": "ro", "tha": "th", "vie": "vi", "ind": "id",
}

var isoLangDisplay = map[string]string{
	"en": "English", "es": "Spanish", "fr": "French", "de": "German",
	"it": "Italian", "pt": "Portuguese", "pt-br": "Portuguese (Brazil)",
	"ja": "Japanese", "ko": "Korean", "zh": "Chinese", "nl": "Dutch",
	"sv": "Swedish", "no": "Norwegian", "da": "Danish", "fi": "Finnish",
	"ru": "Russian", "pl": "Polish", "tr": "Turkish", "ar": "Arabic",
	"he": "Hebrew", "hi": "Hindi", "el": "Greek", "cs": "Czech",
	"hu": "Hungarian", "uk": "Ukrainian", "ro": "Romanian", "th": "Thai",
	"vi": "Vietnamese", "id": "Indonesian",
}

func normalizeLangCode(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "und" {
		return ""
	}
	if mapped, ok := iso3To2Lang[s]; ok {
		return mapped
	}
	return s
}

func displayLanguage(code string) string {
	if code == "" {
		return ""
	}
	if name, ok := isoLangDisplay[code]; ok {
		return name
	}
	if len(code) >= 2 {
		if name, ok := isoLangDisplay[code[:2]]; ok {
			return name
		}
	}
	return strings.ToUpper(code)
}

func formatAudioLabel(st probeStream, ordinal int) string {
	var parts []string
	lang := displayLanguage(normalizeLangCode(st.Tags.Language))
	title := strings.TrimSpace(st.Tags.Title)
	if lang != "" {
		parts = append(parts, lang)
	}
	if title != "" && !strings.EqualFold(title, lang) {
		parts = append(parts, title)
	}
	if len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("Track %d", ordinal+1))
	}
	codec := strings.ToUpper(st.CodecName)
	switch st.CodecName {
	case "eac3":
		codec = "E-AC3"
	case "ac3":
		codec = "AC3"
	case "truehd":
		codec = "TrueHD"
	case "dca":
		codec = "DTS"
	}
	ch := ""
	switch st.Channels {
	case 1:
		ch = "Mono"
	case 2:
		ch = "Stereo"
	case 6:
		ch = "5.1"
	case 8:
		ch = "7.1"
	default:
		if st.Channels > 0 {
			ch = fmt.Sprintf("%dch", st.Channels)
		}
	}
	tech := strings.TrimSpace(codec + " " + ch)
	if tech != "" {
		parts = append(parts, tech)
	}
	return strings.Join(parts, " · ")
}

func formatSubtitleLabel(st probeStream, ordinal int, forced bool) string {
	lang := displayLanguage(normalizeLangCode(st.Tags.Language))
	title := strings.TrimSpace(st.Tags.Title)
	var parts []string
	if lang != "" {
		parts = append(parts, lang)
	}
	if title != "" && !strings.EqualFold(title, lang) {
		parts = append(parts, title)
	}
	if len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("Subtitles %d", ordinal+1))
	}
	label := strings.Join(parts, " · ")
	if forced && !strings.Contains(strings.ToLower(label), "forced") {
		label += " (Forced)"
	}
	return label
}

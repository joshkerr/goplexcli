package libserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SubtitlePrefix prefixes the route that serves a video's sidecar subtitle
// files: /local/sub/<id>/<n>/<filename>. The filename is decoration — it
// gives players the extension and language tag ("Show.S01E02.en.srt") —
// and the file served is always the n-th sidecar found next to the video.
const SubtitlePrefix = "/local/sub/"

// subtitleExts are the sidecar formats served. VobSub (.idx/.sub) is left
// out: an .idx needs its paired .sub beside it, which a player fetching a
// tokenised URL can't resolve.
var subtitleExts = map[string]string{
	".srt": "srt",
	".vtt": "vtt",
	".ass": "ass",
	".ssa": "ssa",
}

// subtitleListTimeout bounds how long listing a video's folder (a mount or
// rclone) may hold up a metadata response; on timeout there are no subs.
const subtitleListTimeout = 5 * time.Second

// sidecar is one subtitle file found next to a video.
type sidecar struct {
	Name     string // file name, e.g. "Show.S01E02.en.srt"
	Local    string // absolute local path, or "" when found through rclone
	Remote   string // rclone path, or "" when found on disk
	Codec    string // srt | vtt | ass | ssa
	Language string // language tag from the name ("en"), or ""
	Forced   bool
	SDH      bool
}

// sidecarFor reports whether name is a subtitle file belonging to the video
// with the given stem: the stem itself, or the stem followed by a separator
// and more ("Movie.en.forced.srt"), so "S01E1" never claims "S01E10.srt".
// Matching ignores case. ok is false for anything else.
func sidecarFor(videoStem, name string) (sidecar, bool) {
	ext := strings.ToLower(filepath.Ext(name))
	codec, ok := subtitleExts[ext]
	if !ok {
		return sidecar{}, false
	}
	stem := name[:len(name)-len(ext)]
	if len(stem) < len(videoStem) || !strings.EqualFold(stem[:len(videoStem)], videoStem) {
		return sidecar{}, false
	}
	rest := stem[len(videoStem):]
	if rest != "" && !strings.ContainsRune("._- ", rune(rest[0])) {
		return sidecar{}, false
	}
	sc := sidecar{Name: name, Codec: codec}
	for _, tok := range strings.FieldsFunc(strings.ToLower(rest), func(r rune) bool {
		return r == '.' || r == '_' || r == '-' || r == ' '
	}) {
		switch {
		case tok == "forced":
			sc.Forced = true
		case tok == "sdh" || tok == "cc" || tok == "hi":
			sc.SDH = true
		case sc.Language == "" && isLangTag(tok):
			sc.Language = tok
		}
	}
	return sc, true
}

// isLangTag reports whether tok looks like an ISO 639-1/2 code ("en", "eng").
func isLangTag(tok string) bool {
	if len(tok) != 2 && len(tok) != 3 {
		return false
	}
	for _, r := range tok {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// sidecars lists the subtitle files next to a video, best-effort: any error
// (folder unreadable, rclone missing or slow) yields none. The folder is read
// from disk, or through rclone when the local path can't be read and the item
// knows its remote. Results are sorted by name so indexes are stable.
func (s *Server) sidecars(ctx context.Context, fi FileInfo) []sidecar {
	stem := strings.TrimSuffix(filepath.Base(fi.Path), filepath.Ext(fi.Path))
	var out []sidecar
	if entries, err := readDirTimeout(filepath.Dir(fi.Path), subtitleListTimeout); err == nil {
		dir := filepath.Dir(fi.Path)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if sc, ok := sidecarFor(stem, e.Name()); ok {
				sc.Local = filepath.Join(dir, e.Name())
				out = append(out, sc)
			}
		}
	} else if fi.Rclone != "" && s.rclone.available() {
		remote := strings.ReplaceAll(fi.Rclone, "\\", "/")
		dir := remoteDir(remote)
		stem = strings.TrimSuffix(path.Base(remote), path.Ext(remote))
		for _, name := range s.rclone.listFiles(ctx, dir) {
			if sc, ok := sidecarFor(stem, name); ok {
				sc.Remote = joinRemote(dir, name)
				out = append(out, sc)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// readDirTimeout is os.ReadDir that gives up after d, so a hung FUSE mount
// can't hold a metadata response. The abandoned read finishes (or stays
// stuck) in its own goroutine.
func readDirTimeout(dir string, d time.Duration) ([]os.DirEntry, error) {
	type result struct {
		entries []os.DirEntry
		err     error
	}
	ch := make(chan result, 1)
	go func() {
		entries, err := os.ReadDir(dir)
		ch <- result{entries, err}
	}()
	select {
	case r := <-ch:
		return r.entries, r.err
	case <-time.After(d):
		return nil, os.ErrDeadlineExceeded
	}
}

// remoteDir is the parent of an rclone path ("remote:a/b.mkv" → "remote:a",
// "remote:b.mkv" → "remote:").
func remoteDir(remote string) string {
	if i := strings.LastIndex(remote, "/"); i >= 0 {
		return remote[:i]
	}
	if i := strings.Index(remote, ":"); i >= 0 {
		return remote[:i+1]
	}
	return ""
}

func joinRemote(dir, name string) string {
	if dir == "" || strings.HasSuffix(dir, ":") || strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "/" + name
}

// listFiles returns the file names directly inside an rclone directory, or
// nil on any error.
func (rs *rcloneStreamer) listFiles(ctx context.Context, dir string) []string {
	ctx, cancel := context.WithTimeout(ctx, subtitleListTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, rs.bin, "lsjson", "--files-only", "--no-mimetype", "--no-modtime", dir).Output()
	if err != nil {
		return nil
	}
	var entries []struct {
		Name string `json:"Name"`
	}
	if json.Unmarshal(out, &entries) != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names
}

// subtitleStreams describes a video's sidecars as Plex external subtitle
// streams (streamType 3 with a key), the shape Plex uses for its own.
func subtitleStreams(id string, subs []sidecar) []metadataStream {
	streams := make([]metadataStream, 0, len(subs))
	for i, sc := range subs {
		st := metadataStream{
			ID:           i + 1,
			StreamType:   3,
			Key:          SubtitlePrefix + id + "/" + strconv.Itoa(i) + "/" + url.PathEscape(sc.Name),
			Codec:        sc.Codec,
			LanguageCode: sc.Language,
			Title:        sc.Name,
		}
		if sc.Forced {
			st.Forced = true
		}
		if sc.SDH {
			st.HearingImpaired = true
		}
		streams = append(streams, st)
	}
	return streams
}

// handleSubtitle serves /local/sub/<id>/<n>[/<name>]: the n-th sidecar of
// the item, as freshly listed. Nothing from the request is joined onto a
// path; the index only picks from the listing.
func (s *Server) handleSubtitle(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 || !validID(parts[0]) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil || n < 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	fi, ok := s.res.Lookup(parts[0])
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	subs := s.sidecars(r.Context(), fi)
	if n >= len(subs) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	sc := subs[n]
	w.Header().Set("Content-Type", subtitleContentType(sc.Codec))
	w.Header().Set("Content-Disposition", contentDisposition("inline", sc.Name))
	if sc.Local != "" {
		f, err := os.Open(sc.Local)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "file missing"})
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "file missing"})
			return
		}
		http.ServeContent(w, r, sc.Name, st.ModTime(), f)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	data, err := exec.CommandContext(ctx, s.rclone.bin, "cat", sc.Remote).Output()
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "rclone cat failed"})
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func subtitleContentType(codec string) string {
	switch codec {
	case "vtt":
		return "text/vtt; charset=utf-8"
	case "srt":
		return "application/x-subrip"
	default:
		return "text/plain; charset=utf-8"
	}
}

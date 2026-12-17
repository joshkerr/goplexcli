package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/plex"
	"github.com/joshkerr/goplexcli/internal/subtitles"
)

// The Wails bridge only needs to know whether a key has been configured.
type SubtitleStatusDTO struct {
	Wyzie      bool            `json:"wyzie"`
	SignedIn   bool            `json:"signedIn"`
	Configured bool            `json:"configured"`
	Choice     subtitles.Match `json:"choice"`
}

func subtitleKey() string { return subtitleCredential("opensubtitles.key") }
func subtitleCredential(name string) string {
	dir, err := config.GetConfigDir()
	if err != nil {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join(dir, name))
	return strings.TrimSpace(string(b))
}

func subtitleClient() *subtitles.Client {
	c := subtitles.New(subtitleKey(), version)
	c.Token = subtitleCredential("opensubtitles.token")
	return c
}

func (a *App) SubtitleLogin(username, password string) error {
	dir, err := config.GetConfigDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "opensubtitles.token")
	if username == "" && password == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	token, err := subtitleClient().Login(ctx, username, password)
	if err != nil {
		return err
	}
	return writeSubtitleFile(path, []byte(token))
}

func (a *App) SaveSubtitleKey(key string) error { return saveProviderKey("opensubtitles.key", key) }
func (a *App) SaveWyzieKey(key string) error    { return saveProviderKey("wyzie.key", key) }
func saveProviderKey(name, key string) error {
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, "\r\n") {
		return errors.New("enter an API key")
	}
	dir, err := config.GetConfigDir()
	if err != nil {
		return err
	}
	return writeSubtitleFile(filepath.Join(dir, name), []byte(key))
}

// The app can start playback while a download is finishing. Publish complete
// files only and use the private permissions of CreateTemp for credentials.
func writeSubtitleFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".subtitle-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	return os.Rename(f.Name(), path)
}

func (a *App) subtitleItem(key string) (*plex.MediaItem, error) {
	if c := a.media(); c != nil {
		for i := range c.Media {
			it := &c.Media[i]
			if it.Key == key && (it.Type == "movie" || it.Type == "episode") {
				return it, nil
			}
		}
	}
	return nil, errors.New("movie or episode no longer in library")
}

func (a *App) SearchSubtitles(key, query, languages string, useWyzie bool) ([]subtitles.Match, error) {
	it, err := a.subtitleItem(key)
	if err != nil {
		return nil, err
	}
	season := int64(-1)
	if it.Type == "episode" {
		season = it.ParentIndex
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if useWyzie {
		rows, err := a.wyzie.Search(ctx, subtitleCredential("wyzie.key"), query, fmt.Sprint(it.Year), languages, int(season), int(it.Index))
		if err != nil {
			return nil, err
		}
		matches := make([]subtitles.Match, 0, len(rows))
		for _, row := range rows {
			matches = append(matches, subtitles.Match{FileID: row.ID, Language: row.Language, Release: row.Release, Downloads: row.DownloadCount, SDH: row.IsHearingImpaired})
		}
		return matches, nil
	}
	return subtitleClient().Search(ctx, query, languages, it.Year, season, it.Index)
}

// The library cache is replaced by LAN sync. Keep local selections separate
// and scope each one by server and item, even within a playlist.
func subtitlePaths(it *plex.MediaItem) (dir, preference string, err error) {
	root, err := config.GetConfigDir()
	if err != nil {
		return "", "", err
	}
	dir = filepath.Join(root, "subtitles")
	hash := sha256.Sum256([]byte(it.ServerURL + "\x00" + it.Key))
	return dir, filepath.Join(dir, fmt.Sprintf("%x.json", hash)), nil
}

func selectedSubtitle(it *plex.MediaItem) (subtitles.Match, string) {
	var match subtitles.Match
	dir, pref, err := subtitlePaths(it)
	if err == nil {
		if b, err := os.ReadFile(pref); err == nil && json.Unmarshal(b, &match) == nil && match.FileID != 0 {
			path := filepath.Join(dir, fmt.Sprintf("%d.srt", match.FileID))
			if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
				return match, path
			}
		}
	}
	return subtitles.Match{}, ""
}

func (a *App) SubtitleStatus(key string) (SubtitleStatusDTO, error) {
	it, err := a.subtitleItem(key)
	if err != nil {
		return SubtitleStatusDTO{}, err
	}
	choice, _ := selectedSubtitle(it)
	return SubtitleStatusDTO{Wyzie: subtitleCredential("wyzie.key") != "", SignedIn: subtitles.TokenActive(subtitleCredential("opensubtitles.token")), Configured: subtitleKey() != "", Choice: choice}, nil
}

// A zero ID restores mpv's normal embedded/sidecar track selection.
func (a *App) SelectSubtitle(key string, match subtitles.Match) error {
	it, err := a.subtitleItem(key)
	if err != nil {
		return err
	}
	dir, pref, err := subtitlePaths(it)
	if err != nil {
		return err
	}
	if match.FileID == 0 {
		if err := os.Remove(pref); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	path := filepath.Join(dir, fmt.Sprintf("%d.srt", match.FileID))
	if st, err := os.Stat(path); err != nil || st.Size() == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		var data []byte
		if match.FileID < 0 {
			data, err = a.wyzie.Download(ctx, subtitleCredential("wyzie.key"), match.FileID)
		} else {
			data, err = subtitleClient().Download(ctx, match.FileID)
		}
		if err != nil {
			return err
		}
		if err := writeSubtitleFile(path, data); err != nil {
			return err
		}
	}
	b, err := json.Marshal(match)
	if err != nil {
		return err
	}
	return writeSubtitleFile(pref, b)
}

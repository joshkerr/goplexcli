package libserver

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestSidecarFor(t *testing.T) {
	tests := []struct {
		name   string
		ok     bool
		lang   string
		forced bool
		sdh    bool
	}{
		{"Show.S01E1.srt", true, "", false, false},
		{"Show.S01E1.en.srt", true, "en", false, false},
		{"show.s01e1.ENG.forced.ass", true, "eng", true, false},
		{"Show.S01E1.en.sdh.vtt", true, "en", false, true},
		{"Show.S01E1 - English.srt", true, "", false, false},
		{"Show.S01E10.en.srt", false, "", false, false}, // another episode
		{"Show.S01E1.en.idx", false, "", false, false},  // VobSub not served
		{"Show.S01E1.nfo", false, "", false, false},
		{"Other.srt", false, "", false, false},
	}
	for _, tt := range tests {
		sc, ok := sidecarFor("Show.S01E1", tt.name)
		if ok != tt.ok || sc.Language != tt.lang || sc.Forced != tt.forced || sc.SDH != tt.sdh {
			t.Errorf("sidecarFor(%q) = %+v, %v; want ok=%v lang=%q forced=%v sdh=%v",
				tt.name, sc, ok, tt.ok, tt.lang, tt.forced, tt.sdh)
		}
	}
}

func TestMetadataListsAndServesSidecars(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "Show.S01E1.mkv")
	files := map[string]string{
		"Show.S01E1.mkv":        "VIDEO",
		"Show.S01E1.en.srt":     "1\n00:00:00,000 --> 00:00:01,000\nhello\n",
		"Show.S01E1.fr.ass":     "[Script Info]\n",
		"Show.S01E10.en.srt":    "wrong episode",
		"Show.S01E1.thumb.jpg":  "JPEG",
		"Show.S01E1.en.srt.bak": "backup",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res := &fakeResolver{items: map[string]FileInfo{"ep": {Path: video, Type: "episode", Title: "Ep"}}}
	srv := httptest.NewServer(New(res, Options{ImageCacheDir: t.TempDir()}))
	defer srv.Close()

	resp, body := get(t, srv.URL+ItemKey("ep"), "Accept", "application/json")
	if resp.StatusCode != 200 {
		t.Fatalf("metadata status %d: %s", resp.StatusCode, body)
	}
	var md metadataResponse
	if err := json.Unmarshal(body, &md); err != nil {
		t.Fatal(err)
	}
	streams := md.MediaContainer.Metadata[0].Media[0].Part[0].Stream
	if len(streams) != 2 {
		t.Fatalf("streams = %+v, want the en.srt and fr.ass only", streams)
	}
	if streams[0].StreamType != 3 || streams[0].Codec != "srt" || streams[0].LanguageCode != "en" ||
		streams[1].Codec != "ass" || streams[1].LanguageCode != "fr" {
		t.Fatalf("bad streams: %+v", streams)
	}

	resp, body = get(t, srv.URL+streams[0].Key)
	if resp.StatusCode != 200 || string(body) != files["Show.S01E1.en.srt"] {
		t.Fatalf("subtitle fetch: status %d body %q", resp.StatusCode, body)
	}

	// The trailing name is decoration: it can't pick a different file.
	resp, body = get(t, srv.URL+SubtitlePrefix+"ep/0/Show.S01E10.en.srt")
	if resp.StatusCode != 200 || string(body) != files["Show.S01E1.en.srt"] {
		t.Fatalf("decorated name: status %d body %q", resp.StatusCode, body)
	}
	for _, p := range []string{
		SubtitlePrefix + "ep/0/..%2F..%2F..%2Fetc%2Fpasswd", // cleaned out of the route
		SubtitlePrefix + "ep/2/x.srt",                       // out of range
		SubtitlePrefix + "ep/-1/x.srt",                      // negative
		SubtitlePrefix + "ep",                               // no index
		SubtitlePrefix + "nope/0/x.srt",
		SubtitlePrefix + "..%2Fep/0/x.srt",
	} {
		if resp, _ := get(t, srv.URL+p); resp.StatusCode != 404 {
			t.Errorf("%s: status %d, want 404", p, resp.StatusCode)
		}
	}
}

func TestMetadataWithoutSidecarsOmitsStreams(t *testing.T) {
	fx := newFixture(t, Options{})
	_, body := get(t, fx.srv.URL+ItemKey(fx.id), "Accept", "application/json")
	var raw struct {
		MediaContainer struct {
			Metadata []struct {
				Media []struct {
					Part []map[string]any `json:"Part"`
				} `json:"Media"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if _, has := raw.MediaContainer.Metadata[0].Media[0].Part[0]["Stream"]; has {
		t.Fatalf("Stream present with no sidecars: %s", body)
	}
}

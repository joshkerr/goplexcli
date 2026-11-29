package plex

import (
	"reflect"
	"testing"
)

func TestStreamFromMetadataSubtitles(t *testing.T) {
	c := &Client{serverURL: "http://srv:47822", token: "tok"}
	body := []byte(`{"MediaContainer":{"Metadata":[{"Media":[{"Part":[{
		"key":"/local/file/ep",
		"Stream":[
			{"streamType":1},
			{"streamType":3,"codec":"srt"},
			{"streamType":3,"key":"/local/sub/ep/0/Show.en.srt"},
			{"streamType":3,"key":"/library/streams/9?encoding=utf-8"}
		]}]}]}]}}`)
	st, err := c.streamFromMetadata("/local/metadata/ep", body)
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != "http://srv:47822/local/file/ep?download=1&X-Plex-Token=tok" {
		t.Errorf("URL = %q", st.URL)
	}
	want := []string{
		"http://srv:47822/local/sub/ep/0/Show.en.srt?X-Plex-Token=tok",
		"http://srv:47822/library/streams/9?encoding=utf-8&X-Plex-Token=tok",
	}
	if !reflect.DeepEqual(st.SubtitleURLs, want) {
		t.Errorf("SubtitleURLs = %q, want %q (embedded tracks have no key)", st.SubtitleURLs, want)
	}

	// An older server that lists no streams plays without subtitles.
	st, err = c.streamFromMetadata("k", []byte(`{"MediaContainer":{"Metadata":[{"Media":[{"Part":[{"key":"/p"}]}]}]}}`))
	if err != nil || st.URL == "" || len(st.SubtitleURLs) != 0 {
		t.Errorf("no streams: %+v, %v", st, err)
	}
}

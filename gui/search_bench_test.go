package main

import (
	"fmt"
	"testing"

	"github.com/joshkerr/goplexcli/internal/cache"
	"github.com/joshkerr/goplexcli/internal/plex"
)

func BenchmarkLibrarySearch(b *testing.B) {
	a := NewApp()
	c := &cache.Cache{}
	for i := 0; i < 20000; i++ {
		title := fmt.Sprintf("Movie %05d", i)
		item := plex.MediaItem{Key: title, Title: title, Type: "movie", Year: 2000 + i%25}
		if i >= 10000 {
			item.Type = "episode"
			item.ParentTitle = fmt.Sprintf("Show %d", i/10)
		}
		c.Media = append(c.Media, item)
	}
	a.setMedia(c)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(a.Search("09999")) == 0 {
			b.Fatal("no matches")
		}
	}
}

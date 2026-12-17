package main

import (
	"testing"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func TestScreenChoices(t *testing.T) {
	screens := []wruntime.Screen{{IsPrimary: true}, {}}
	// ScreenSize is internal to wails, so the sizes are set field by field.
	screens[0].Size.Width, screens[0].Size.Height = 1728, 1117
	screens[1].Size.Width, screens[1].Size.Height = 1920, 1080
	got := screenChoices(screens)
	want := []ScreenDTO{{1, "Screen 1 · 1728 × 1117 (main)"}, {2, "Screen 2 · 1920 × 1080"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := screenChoices(nil); got == nil || len(got) != 0 {
		t.Errorf("no screens: got %#v, want an empty slice", got)
	}
}

package main

import (
	"fmt"

	"github.com/joshkerr/goplexcli/internal/player"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// ScreenDTO is one monitor as Settings offers it for playback.
type ScreenDTO struct {
	Number int    `json:"number"` // 1-based, as stored in PlayerScreen
	Label  string `json:"label"`
}

// Screens lists the monitors for Settings → Preferences' "Play on" choice.
func (a *App) Screens() []ScreenDTO {
	return screenChoices(a.mpvScreens())
}

// mpvScreens lists the monitors, or nil when that cannot be determined.
func (a *App) mpvScreens() []wruntime.Screen {
	if a.ctx == nil {
		return nil
	}
	screens, err := wruntime.ScreenGetAll(a.ctx)
	if err != nil {
		return nil
	}
	return screens
}

// playerScreens converts the platform's monitor list to the player package's
// form, used to plan where mpv opens.
func playerScreens(screens []wruntime.Screen) []player.Screen {
	out := make([]player.Screen, len(screens))
	for i, s := range screens {
		out[i] = player.Screen{
			Primary: s.IsPrimary,
			Current: s.IsCurrent,
			Width:   s.Size.Width,
			Height:  s.Size.Height,
		}
	}
	return out
}

func screenChoices(screens []wruntime.Screen) []ScreenDTO {
	out := make([]ScreenDTO, 0, len(screens))
	for i, s := range screens {
		label := fmt.Sprintf("Screen %d · %d × %d", i+1, s.Size.Width, s.Size.Height)
		if s.IsPrimary {
			label += " (main)"
		}
		out = append(out, ScreenDTO{Number: i + 1, Label: label})
	}
	return out
}

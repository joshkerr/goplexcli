// Command goplexcli-gui is a cross-platform desktop GUI for GoplexCLI.
//
// It is a Wails v2 application: this Go package is the backend and exposes the
// methods on *App to a React/TypeScript frontend (see ./frontend). All real
// work is delegated to the same internal packages the CLI uses, so the GUI and
// CLI share one implementation of Plex access, caching, playback and downloads.
package main

import (
	"context"
	"embed"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// Launched from Finder/Dock the process gets the minimal system PATH;
	// widen it so mpv/rclone installed via Homebrew & co. are found.
	augmentPath()

	app := NewApp()

	err := wails.Run(&options.App{
		Title:     "GoplexCLI",
		Width:     1320,
		Height:    860,
		MinWidth:  minWindowW,
		MinHeight: minWindowH,
		// Wails' Linux backend turns a zero max size into the size of the
		// monitor the window opened on and bakes that into the GTK geometry
		// hints, which then caps maximize on any larger display the window
		// is moved to. A large explicit max sidesteps that.
		MaxWidth:  maxWindowW,
		MaxHeight: maxWindowH,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 9, G: 11, B: 17, A: 1},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		// Capture window geometry here rather than OnShutdown: this hook runs
		// while the native window is still alive, so maximized state and size
		// read reliably. Returning false lets the close proceed.
		OnBeforeClose: func(ctx context.Context) bool {
			app.captureWindowState(ctx)
			return false
		},
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
		},
		Linux: &linux.Options{
			WebviewGpuPolicy: linuxGpuPolicy(os.Getenv("GOPLEXCLI_GUI_GPU")),
		},
		Mac: &mac.Options{
			TitleBar:             mac.TitleBarHiddenInset(),
			WebviewIsTransparent: true,
			WindowIsTranslucent:  true,
		},
	})
	if err != nil {
		println("Error:", err.Error())
	}
}

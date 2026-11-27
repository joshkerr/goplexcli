package main

import (
	"strings"

	"github.com/wailsapp/wails/v2/pkg/options/linux"
)

// linuxGpuPolicy picks WebKitGTK's hardware acceleration. It is on: without
// Linux options Wails forces it off (wailsapp/wails#2977), and software
// rendering scrolls a large grid at well under the display's frame rate.
// What hangs the GPU path (WebKitGTK 2.54's DMA-BUF renderer stops painting
// once a page has ~20 backdrop-filter layers, seen on Intel Panther Lake /
// Mesa 26.2) is kept out by index.css, which drops every backdrop blur on
// Linux. GOPLEXCLI_GUI_GPU=off (or never/0/false/no) goes back to software rendering for a
// driver that draws a blank or frozen window.
func linuxGpuPolicy(env string) linux.WebviewGpuPolicy {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "off", "never", "0", "false", "no":
		return linux.WebviewGpuPolicyNever
	}
	return linux.WebviewGpuPolicyAlways
}

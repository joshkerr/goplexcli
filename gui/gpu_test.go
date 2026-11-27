package main

import (
	"testing"

	"github.com/wailsapp/wails/v2/pkg/options/linux"
)

func TestLinuxGpuPolicy(t *testing.T) {
	for env, want := range map[string]linux.WebviewGpuPolicy{
		"":      linux.WebviewGpuPolicyAlways,
		"on":    linux.WebviewGpuPolicyAlways,
		"junk":  linux.WebviewGpuPolicyAlways,
		"off":   linux.WebviewGpuPolicyNever,
		" OFF ": linux.WebviewGpuPolicyNever,
		"0":     linux.WebviewGpuPolicyNever,
		"never": linux.WebviewGpuPolicyNever,
	} {
		if got := linuxGpuPolicy(env); got != want {
			t.Errorf("linuxGpuPolicy(%q) = %v, want %v", env, got, want)
		}
	}
}

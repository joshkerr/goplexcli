package player

import (
	"os"
	"strings"
	"testing"
)

func TestCurrentScreenIndex(t *testing.T) {
	screens := []Screen{{Primary: true}, {Current: true}, {}}
	if got := currentScreenIndex(screens); got != 1 {
		t.Errorf("got %d, want 1 (the current screen)", got)
	}
	if got := currentScreenIndex([]Screen{{Primary: true}}); got != ScreenAny {
		t.Errorf("no current screen: got %d, want ScreenAny", got)
	}
	if got := currentScreenIndex(nil); got != ScreenAny {
		t.Errorf("no screens: got %d, want ScreenAny", got)
	}
}

// The next-screen script is told the monitor count and where playback starts,
// and whether that start is certain (pinned) or a guess it should check.
func TestPlanScreen(t *testing.T) {
	two := []Screen{{Primary: true}, {Current: true}}

	plan := PlanScreen(two, true, 0)
	if plan.Screen != 1 || strings.Join(plan.ScriptOpts, " ") != "--script-opts-append=goplexcli-screens=2 --script-opts-append=goplexcli-screen=1 --script-opts-append=goplexcli-screen-known=yes" {
		t.Errorf("pinned: got %d %v", plan.Screen, plan.ScriptOpts)
	}

	plan = PlanScreen(two, false, 0)
	if plan.Screen != ScreenAny || strings.Join(plan.ScriptOpts, " ") != "--script-opts-append=goplexcli-screens=2 --script-opts-append=goplexcli-screen=1" {
		t.Errorf("unpinned: got %d %v", plan.Screen, plan.ScriptOpts)
	}

	plan = PlanScreen([]Screen{{}, {}}, true, 0)
	if plan.Screen != ScreenAny || strings.Join(plan.ScriptOpts, " ") != "--script-opts-append=goplexcli-screens=2 --script-opts-append=goplexcli-screen=0" {
		t.Errorf("no current screen: got %d %v", plan.Screen, plan.ScriptOpts)
	}

	for _, screens := range [][]Screen{nil, {{Current: true}}} {
		if plan := PlanScreen(screens, true, 0); plan.ScriptOpts != nil {
			t.Errorf("%d screens: got %v, want no script", len(screens), plan.ScriptOpts)
		}
	}
}

// A chosen screen pins playback there on every platform; one that is no
// longer connected falls back to following the GUI.
func TestPlanScreenChosen(t *testing.T) {
	two := []Screen{{Primary: true, Current: true}, {}}
	plan := PlanScreen(two, false, 2)
	if plan.Screen != 1 || strings.Join(plan.ScriptOpts, " ") != "--script-opts-append=goplexcli-screens=2 --script-opts-append=goplexcli-screen=1 --script-opts-append=goplexcli-screen-known=yes" {
		t.Errorf("screen 2 chosen: got %d %v", plan.Screen, plan.ScriptOpts)
	}
	if plan := PlanScreen(two, false, 3); plan.Screen != ScreenAny {
		t.Errorf("disconnected screen 3: got %d, want ScreenAny", plan.Screen)
	}
	if plan := PlanScreen(two, true, 3); plan.Screen != 0 {
		t.Errorf("disconnected screen 3, pinned: got %d, want the GUI's screen 0", plan.Screen)
	}
	if plan := PlanScreen([]Screen{{Current: true}}, false, 1); plan.Screen != 0 || plan.ScriptOpts != nil {
		t.Errorf("one screen chosen: got %d %v", plan.Screen, plan.ScriptOpts)
	}
}

func TestMPVArgsScreen(t *testing.T) {
	plan := &ScreenPlan{Screen: 1}
	joined := strings.Join(buildMPVArgs([]string{"x.mkv"}, "", 0, true, plan), " ")
	// Both: the window must be created on the screen it fullscreens on, or
	// it crosses a DPI boundary on the way, which is what mpv gets wrong.
	for _, want := range []string{"--fs", "--screen=1", "--fs-screen=1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %s in %s", want, joined)
		}
	}
	if joined := strings.Join(buildMPVArgs([]string{"x.mkv"}, "", 0, true, &ScreenPlan{Screen: ScreenAny}), " "); strings.Contains(joined, "screen=") || !strings.Contains(joined, "--fs") {
		t.Errorf("ScreenAny must leave the choice to mpv, got %s", joined)
	}
	if joined := strings.Join(buildMPVArgs([]string{"x.mkv"}, "", 0, false, nil), " "); strings.Contains(joined, "screen=") || strings.Contains(joined, "--fs") {
		t.Errorf("nil screen plan must leave the choice to mpv, got %s", joined)
	}
}

func TestMPVScreensScriptBindsTab(t *testing.T) {
	path := writeMPVScript("goplexcli-mpv-screens-*.lua", mpvScreensScript)
	if path == "" {
		t.Fatal("no script written")
	}
	defer os.Remove(path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != mpvScreensScript || !strings.Contains(mpvScreensScript, `add_key_binding("TAB"`) {
		t.Errorf("script on disk does not match the embedded one, or binds no TAB")
	}
}

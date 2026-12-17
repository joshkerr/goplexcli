package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/joshkerr/goplexcli/internal/progress"
)

// The fit check only ever acts on a complete, settled picture of the window.
func TestFullscreenFit(t *testing.T) {
	// probe feeds one full probe's readings and returns the last verdict.
	probe := func(f *fullscreenFit, fullscreen bool, osdW, osdH, dispW, dispH float64) fitVerdict {
		f.observe("fullscreen", fullscreen, nil)
		f.observe("osd-width", osdW, nil)
		f.observe("osd-height", osdH, nil)
		f.observe("display-width", dispW, nil)
		return f.observe("display-height", dispH, nil)
	}

	t.Run("window filling the screen is fine", func(t *testing.T) {
		var f fullscreenFit
		if v := probe(&f, true, 3840, 2400, 3840, 2400); v != fitOK {
			t.Errorf("got %v, want fitOK", v)
		}
	})

	t.Run("half-size window is repaired only once the mismatch persists", func(t *testing.T) {
		// The real thing, as measured: mpv on a 3840x2400 monitor with a
		// "fullscreen" window of 2840x1760.
		var f fullscreenFit
		if v := probe(&f, true, 2840, 1760, 3840, 2400); v != fitPending {
			t.Errorf("first mismatch: got %v, want fitPending (could be mid-transition)", v)
		}
		if v := probe(&f, true, 2840, 1760, 3840, 2400); v != fitRepair {
			t.Errorf("second mismatch: got %v, want fitRepair", v)
		}
	})

	t.Run("window not up yet keeps probing", func(t *testing.T) {
		var f fullscreenFit
		if v := probe(&f, true, 0, 0, 3840, 2400); v != fitPending {
			t.Errorf("got %v, want fitPending", v)
		}
		// Properties mpv can't answer yet keep the probe pending too.
		f = fullscreenFit{}
		f.observe("fullscreen", true, nil)
		f.observe("osd-width", nil, fmt.Errorf("MPV error: property unavailable"))
		f.observe("osd-height", 2400.0, nil)
		f.observe("display-width", 3840.0, nil)
		if v := f.observe("display-height", 2400.0, nil); v != fitPending {
			t.Errorf("incomplete probe: got %v, want fitPending", v)
		}
	})

	t.Run("user already left fullscreen: nothing to fix", func(t *testing.T) {
		var f fullscreenFit
		if v := probe(&f, false, 1920, 1080, 3840, 2400); v != fitOK {
			t.Errorf("got %v, want fitOK", v)
		}
	})

	t.Run("verdict waits for the last reply of a probe", func(t *testing.T) {
		var f fullscreenFit
		f.observe("display-height", 2400.0, nil)
		f.observe("display-width", 3840.0, nil)
		f.observe("osd-height", 2400.0, nil)
		f.observe("osd-width", 3840.0, nil)
		if v := f.observe("fullscreen", true, nil); v != fitPending {
			t.Errorf("out-of-order first probe: got %v, want fitPending", v)
		}
		if v := probe(&f, true, 3840, 2400, 3840, 2400); v != fitOK {
			t.Errorf("next complete probe: got %v, want fitOK", v)
		}
	})

	t.Run("other requests are ignored", func(t *testing.T) {
		var f fullscreenFit
		if v := f.observe("time-pos", 12.5, nil); v != fitPending {
			t.Errorf("got %v, want fitPending", v)
		}
	})
}

// fakeMPV answers the fit probe's property requests with canned values and
// reports every set_property it receives, so the repair can be exercised end
// to end without a display.
type fakeMPV struct {
	props map[string]string // property -> JSON data; missing means unavailable
	sets  chan string       // "fullscreen=false", ...
}

func (f *fakeMPV) serve(t *testing.T, conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		var req struct {
			Command   []json.RawMessage `json:"command"`
			RequestID int               `json:"request_id"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || len(req.Command) < 2 {
			t.Errorf("bad request %q", scanner.Text())
			continue
		}
		var op, prop string
		if json.Unmarshal(req.Command[0], &op) != nil || json.Unmarshal(req.Command[1], &prop) != nil {
			t.Errorf("bad command %q", scanner.Text())
			continue
		}
		switch op {
		case "get_property":
			reply := fmt.Sprintf(`{"request_id":%d,"error":"property unavailable"}`, req.RequestID)
			if data, ok := f.props[prop]; ok {
				reply = fmt.Sprintf(`{"request_id":%d,"error":"success","data":%s}`, req.RequestID, data)
			}
			if _, err := conn.Write([]byte(reply + "\n")); err != nil {
				return
			}
		case "set_property":
			f.sets <- prop + "=" + strings.TrimSpace(string(req.Command[2]))
			reply := fmt.Sprintf(`{"request_id":%d,"error":"success"}`, req.RequestID)
			if _, err := conn.Write([]byte(reply + "\n")); err != nil {
				return
			}
		}
	}
}

// runFit points a real progress.MPVClient at a fake mpv socket and runs the
// fullscreen-fit check against it.
func runFit(t *testing.T, props map[string]string) (sets <-chan string, stop func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake mpv uses a Unix socket")
	}
	// Keep the socket path short: macOS limits sun_path to 104 bytes, and
	// t.TempDir() embeds the full subtest name.
	dir, err := os.MkdirTemp("", "mpvfit-")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "mpv.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	fake := &fakeMPV{props: props, sets: make(chan string, 16)}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		fake.serve(t, conn)
	}()

	client := progress.NewMPVClient(socket)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := client.ConnectWithContext(ctx); err != nil {
		cancel()
		ln.Close()
		t.Fatalf("connect: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runFullscreenFit(ctx, client, 2*time.Millisecond, 300*time.Millisecond)
	}()
	return fake.sets, func() {
		cancel()
		_ = client.Close()
		ln.Close()
		<-done
	}
}

func TestFullscreenFitRepairOverIPC(t *testing.T) {
	t.Run("half-size fullscreen window gets fullscreen toggled off and on", func(t *testing.T) {
		sets, stop := runFit(t, map[string]string{
			"fullscreen": "true", "osd-width": "2840", "osd-height": "1760",
			"display-width": "3840", "display-height": "2400",
		})
		defer stop()
		var got []string
		timeout := time.After(5 * time.Second)
		for len(got) < 2 {
			select {
			case s := <-sets:
				got = append(got, s)
			case <-timeout:
				t.Fatalf("repair never sent; got %v", got)
			}
		}
		if want := []string{"fullscreen=false", "fullscreen=true"}; strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("got %v, want %v", got, want)
		}
		// One repair only: the probe stops once it has acted.
		select {
		case s := <-sets:
			t.Errorf("unexpected further command %q", s)
		case <-time.After(50 * time.Millisecond):
		}
	})

	t.Run("window that fills the screen is left alone", func(t *testing.T) {
		sets, stop := runFit(t, map[string]string{
			"fullscreen": "true", "osd-width": "3840", "osd-height": "2400",
			"display-width": "3840", "display-height": "2400",
		})
		defer stop()
		select {
		case s := <-sets:
			t.Errorf("unexpected command %q", s)
		case <-time.After(100 * time.Millisecond):
		}
	})

	t.Run("window that never comes up is left alone", func(t *testing.T) {
		// Properties unavailable throughout (mpv died before opening a
		// window, say): the probe must run out quietly, not act.
		sets, stop := runFit(t, map[string]string{"fullscreen": "true"})
		defer stop()
		select {
		case s := <-sets:
			t.Errorf("unexpected command %q", s)
		case <-time.After(350 * time.Millisecond):
		}
	})
}

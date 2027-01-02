// SPDX-License-Identifier: Unlicense OR MIT

//go:build linux && !android && !nowayland

package app

import (
	"os"
	"testing"
	"time"

	"github.com/yongjohnlee80/gio/io/system"
	"github.com/yongjohnlee80/gio/op"
)

// TestTheProgramsOwnCloseEndsAnIdleWindow: a Perform of ActionClose from another goroutine ends a window whose
// loop sleeps, with nothing else to wake it. Before, the window stayed until the next event of the system's, a
// key say, which a screen without keyboard and pointer never has.
func TestTheProgramsOwnCloseEndsAnIdleWindow(t *testing.T) {
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("no Wayland compositor")
	}
	w := new(Window)
	w.Option(Size(200, 100))
	shown, ended := make(chan struct{}, 1), make(chan error, 1)
	go func() {
		var ops op.Ops
		for {
			switch e := w.Event().(type) {
			case FrameEvent:
				ops.Reset()
				e.Frame(&ops)
				select {
				case shown <- struct{}{}:
				default:
				}
			case DestroyEvent:
				ended <- e.Err
				return
			}
		}
	}()
	select {
	case <-shown:
	case err := <-ended:
		t.Fatalf("no window: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the window drew nothing")
	}
	time.Sleep(500 * time.Millisecond) // idle
	w.Perform(system.ActionClose)
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("the window ended with %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the window is still there, 3 s after its program closed it")
	}
}

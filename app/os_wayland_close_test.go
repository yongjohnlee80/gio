// SPDX-License-Identifier: Unlicense OR MIT

//go:build linux && !android && !nowayland

package app

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/gio/io/system"
	"github.com/yongjohnlee80/gio/io/transfer"
	"github.com/yongjohnlee80/gio/op"
)

// waylandWindow is a window of a real compositor, drawn once: frames gets a value for each frame drawn
// since, as far as it is read, and ended the window's end.
func waylandWindow(t *testing.T) (w *Window, frames chan struct{}, ended chan error) {
	t.Helper()
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("no Wayland compositor")
	}
	w = new(Window)
	w.Option(Size(200, 100))
	frames, ended = make(chan struct{}, 1), make(chan error, 1)
	go func() {
		var ops op.Ops
		for {
			switch e := w.Event().(type) {
			case FrameEvent:
				ops.Reset()
				e.Frame(&ops)
				select {
				case frames <- struct{}{}:
				default:
				}
			case DestroyEvent:
				ended <- e.Err
				return
			}
		}
	}()
	select {
	case <-frames:
	case err := <-ended:
		t.Fatalf("no window: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the window drew nothing")
	}
	return w, frames, ended
}

// TestTheProgramsOwnCloseEndsAnIdleWindow: a Perform of ActionClose from another goroutine ends a window whose
// loop sleeps, with nothing else to wake it. Before, the window stayed until the next event of the system's, a
// key say, which a screen without keyboard and pointer never has.
func TestTheProgramsOwnCloseEndsAnIdleWindow(t *testing.T) {
	w, _, ended := waylandWindow(t)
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

// TestAnInvalidateIsDrawnAfterAWakeBesideAClipboardRead: a clipboard's text and a wake reach the loop in one
// pass. Before, it took one of the two by chance; when that was the text, the wake stayed behind, and no later
// Invalidate woke the loop again.
func TestAnInvalidateIsDrawnAfterAWakeBesideAClipboardRead(t *testing.T) {
	w, frames, ended := waylandWindow(t)
	d := w.driver.(*window)
	for i := range 20 {
		time.Sleep(50 * time.Millisecond) // idle
		d.clipReads <- transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader("text")) }}
		select {
		case d.wakeups <- struct{}{}:
		default:
		}
		d.disp.wakeup()
		time.Sleep(50 * time.Millisecond)
		select {
		case <-frames: // the wake's own
		default:
		}
		w.Invalidate()
		select {
		case <-frames:
		case <-time.After(2 * time.Second):
			t.Fatalf("round %d: what an Invalidate asked for is not drawn, 2 s later", i)
		}
	}
	w.Perform(system.ActionClose)
	w.Perform(system.ActionClose) // a second one, before the first has ended it
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("the window is still there, 3 s after its program closed it")
	}
}

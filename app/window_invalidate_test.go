// SPDX-License-Identifier: Unlicense OR MIT

package app

import "testing"

// invalidations is a driver that counts the frames it is asked for.
type invalidations struct {
	driver
	n int
}

func (d *invalidations) Invalidate() { d.n++ }

// An Invalidate that comes while the program draws a frame leads to another frame: what it is for may have
// changed after the frame was made up. Before, it was dropped when an Invalidate had led to the frame, and a
// picture that a stream was given meanwhile showed only with the next input.
func TestInvalidateWhileAFrameIsDrawn(t *testing.T) {
	d := &invalidations{}
	w := &Window{driver: d}
	if _, ok := w.nextEvent(); ok {
		t.Fatal("an event in a new window")
	}
	w.Invalidate()
	w.Invalidate() // one that waits already is enough
	if d.n != 1 {
		t.Fatalf("idle, asked for %d frames; want 1", d.n)
	}
	w.coalesced.frame = &frameEvent{}
	if e, ok := w.nextEvent(); !ok {
		t.Fatalf("no frame: %v", e)
	}
	w.Invalidate() // from another goroutine, say, while the program draws
	w.Invalidate()
	if d.n != 2 {
		t.Errorf("while a frame is drawn, asked for %d frames more; want 1", d.n-1)
	}
}

// SPDX-License-Identifier: Unlicense OR MIT

package app

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/yongjohnlee80/gio/gpu"
	"github.com/yongjohnlee80/gio/op"
)

type skipContext struct {
	context             // panics if anything else is called
	target, refresh     []error
	refreshes, presents int
	released, stalled   bool
	locked              int
}

func pop(errs *[]error) error {
	if len(*errs) == 0 {
		return nil
	}
	err := (*errs)[0]
	*errs = (*errs)[1:]
	return err
}

func (c *skipContext) RenderTarget() (gpu.RenderTarget, error) { return nil, pop(&c.target) }
func (c *skipContext) Refresh() error                          { c.refreshes++; return pop(&c.refresh) }
func (c *skipContext) Present() error                          { c.presents++; return nil }
func (c *skipContext) Lock() error                             { c.locked++; return nil }
func (c *skipContext) Unlock()                                 { c.locked-- }
func (c *skipContext) Release()                                { c.released = true }
func (c *skipContext) Stalled() bool                           { return c.stalled }

type skipGPU struct {
	gpu.GPU
	frames   int
	released bool
}

func (g *skipGPU) Clear(color.NRGBA)                                  {}
func (g *skipGPU) Frame(*op.Ops, gpu.RenderTarget, image.Point) error { g.frames++; return nil }
func (g *skipGPU) Release()                                           { g.released = true }

type skipDriver struct {
	driver
	skipped     int
	animating   bool
	invalidated chan struct{}
}

func (d *skipDriver) SetAnimating(on bool) { d.animating = on }
func (d *skipDriver) Invalidate()          { d.invalidated <- struct{}{} }

func (d *skipDriver) SkipFrame() { d.skipped++ }

func skipWindow(c *skipContext) (*Window, *skipGPU, *skipDriver) {
	w, g, d := new(Window), new(skipGPU), &skipDriver{invalidated: make(chan struct{}, 8)}
	w.ctx, w.gpu, w.driver = c, g, d
	return w, g, d
}

// A frame with nothing to draw on in time is skipped: the client goes on, the window keeps its GPU,
// the driver hears that nothing was presented, and the frame is due again soon, not at once.
func TestASkippedFrameIsDrawnAgain(t *testing.T) {
	c := &skipContext{target: []error{errNoFrame}}
	w, g, d := skipWindow(c)
	ack := make(chan struct{}, 1)
	began := time.Now()
	if err := w.validateAndProcess(image.Pt(1, 1), false, new(op.Ops), ack); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ack:
	default:
		t.Fatal("the client was left waiting")
	}
	if g.frames != 0 || c.presents != 0 || d.skipped != 1 || c.released || g.released || c.locked != 0 {
		t.Fatalf("drawn %d, presented %d, the driver told %d times, released %v, locks held %d", g.frames, c.presents, d.skipped, c.released, c.locked)
	}
	if !w.hasNextFrame || w.nextFrame.Before(began.Add(skippedFrameDelay)) {
		t.Fatalf("the next frame: %v %v after, want it in %v", w.hasNextFrame, w.nextFrame.Sub(began), skippedFrameDelay)
	}
	if err := w.validateAndProcess(image.Pt(1, 1), false, new(op.Ops), nil); err != nil || g.frames != 1 || c.presents != 1 {
		t.Fatalf("the frame after: %v, drawn %d, presented %d", err, g.frames, c.presents)
	}
}

// A frame skipped in the middle of an animation, or with a redraw asked for at once, is drawn again
// by the timer after skippedFrameDelay: the animation is stopped in the window and the driver, for
// no presented frame brings its next, and it starts again when the timer wakes the window.
func TestASkippedAnimationFrameIsDrawnAgain(t *testing.T) {
	for _, atOnce := range []bool{false, true} {
		w, _, d := skipWindow(&skipContext{target: []error{errNoFrame}})
		w.mayInvalidate = true
		w.animating, d.animating = true, true
		if atOnce {
			w.queue.Source().Execute(op.InvalidateCmd{})
		}
		began := time.Now()
		if err := w.validateAndProcess(image.Pt(1, 1), false, new(op.Ops), nil); err != nil {
			t.Fatal(err)
		}
		for range 3 { // as updateState does, and any event after it
			if at, ok := w.queue.WakeupTime(); ok {
				w.setNextFrame(at)
			}
			w.setNextFrame(time.Time{})
			w.updateAnimation()
			if w.animating || d.animating {
				t.Fatalf("a redraw at once %v: animating %v, the driver %v; want it stopped until the timer", atOnce, w.animating, d.animating)
			}
		}
		select {
		case <-d.invalidated:
		case <-time.After(20 * skippedFrameDelay):
			t.Fatalf("a redraw at once %v: the window was never woken", atOnce)
		}
		if waited := time.Since(began); waited < skippedFrameDelay {
			t.Fatalf("a redraw at once %v: woken after %v, want %v", atOnce, waited, skippedFrameDelay)
		}
		w.setNextFrame(time.Time{}) // the wakeup's
		w.updateAnimation()
		if !w.animating || !d.animating {
			t.Fatalf("a redraw at once %v: woken, animating %v, the driver %v; want the frame drawn", atOnce, w.animating, d.animating)
		}
	}
}

// A refresh the GPU was too busy for, or that a passing state of the surface refused, is made with
// the next frame, which didn't ask for one.
func TestARefreshSkippedIsMadeLater(t *testing.T) {
	for _, refused := range []error{errNoFrame, errOutOfDate} {
		testARefreshSkippedIsMadeLater(t, refused)
	}
}

func testARefreshSkippedIsMadeLater(t *testing.T, refused error) {
	c := &skipContext{refresh: []error{refused}}
	w, g, d := skipWindow(c)
	if err := w.validateAndProcess(image.Pt(1, 1), true, new(op.Ops), nil); err != nil || g.frames != 0 || d.skipped != 1 {
		t.Fatalf("%v, drawn %d, the driver told %d times", err, g.frames, d.skipped)
	}
	for want := 2; want <= 3; want++ {
		if err := w.validateAndProcess(image.Pt(1, 1), false, new(op.Ops), nil); err != nil {
			t.Fatal(err)
		}
		if c.refreshes != 2 || g.frames != want-1 {
			t.Fatalf("refreshed %d times, drawn %d", c.refreshes, g.frames)
		}
	}
}

// Closing a window whose GPU never finished a frame waits for nothing; any other releases it all.
func TestAStalledGPUIsLetGoOf(t *testing.T) {
	for _, stalled := range []bool{false, true} {
		c := &skipContext{stalled: stalled}
		w, g, _ := skipWindow(c)
		w.destroyGPU()
		if w.ctx != nil || w.gpu != nil || c.released == stalled || g.released == stalled {
			t.Fatalf("stalled %v: released the context %v, the GPU %v", stalled, c.released, g.released)
		}
	}
	new(Window).destroyGPU() // with no context at all

	// the view goes first as a window closes, and waits for nothing either
	for _, stalled := range []bool{false, true} {
		c := &skipContext{stalled: stalled}
		w, g, _ := skipWindow(c)
		w.processEvent(goneView{})
		if w.gpu != nil || g.released == stalled || (w.ctx == nil) != stalled {
			t.Fatalf("its view gone, stalled %v: released the GPU %v, kept the context %v", stalled, g.released, w.ctx != nil)
		}
		w.destroyGPU()
		if c.released == stalled {
			t.Fatalf("its view gone, then closed, stalled %v: released the context %v", stalled, c.released)
		}
	}
}

type goneView struct{}

func (goneView) implementsViewEvent() {}
func (goneView) ImplementsEvent()     {}
func (goneView) Valid() bool          { return false }

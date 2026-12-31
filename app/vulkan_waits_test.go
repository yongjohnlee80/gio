// SPDX-License-Identifier: Unlicense OR MIT

//go:build (linux || freebsd) && !novulkan

package app

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/yongjohnlee80/gio/gpu"
	"github.com/yongjohnlee80/gio/internal/vk"
)

// fakeSwapchain is a fence and a swapchain as a frame's waits see them. A wait past its time fails,
// where a real one with no bound would never return.
type fakeSwapchain struct {
	signaled   bool
	held       bool  // the compositor holds every image
	acquireErr error // the next acquire's, once
	fenceErr   error
	waited     []time.Duration
}

func (f *fakeSwapchain) next(w *frameWaits) (int, error) {
	return w.next(
		func(d time.Duration) error {
			f.waited = append(f.waited, d)
			if f.fenceErr != nil {
				return f.fenceErr
			}
			if !f.signaled {
				return fmt.Errorf("wait: %w", vk.TIMEOUT)
			}
			return nil
		},
		func(d time.Duration) (int, error) {
			f.waited = append(f.waited, d)
			if err := f.acquireErr; err != nil {
				f.acquireErr = nil
				return 3, fmt.Errorf("acquire: %w", err)
			}
			if f.held {
				return 0, fmt.Errorf("acquire: %w", vk.TIMEOUT)
			}
			return 3, nil
		},
		func() { f.signaled = false })
}

// A frame that finds its swapchain out of date submits nothing, so its fence stays signaled: the
// frame after the swapchain is made anew has an image at once. (Reset first, the fence was never
// signaled again, and the next frame waited for it for good.)
func TestAnOutOfDateSwapchainLeavesTheFenceSignaled(t *testing.T) {
	for _, failure := range []error{vk.ERROR_OUT_OF_DATE_KHR, vk.NOT_READY, vk.TIMEOUT} {
		f, w := &fakeSwapchain{signaled: true, acquireErr: failure}, &frameWaits{}
		if _, err := f.next(w); err == nil {
			t.Fatalf("%v: no error", failure)
		}
		if idx, err := f.next(w); err != nil || idx != 3 {
			t.Fatalf("%v, the frame after: %d %v, want an image", failure, idx, err)
		}
		if f.signaled {
			t.Fatal("the fence was not reset for the frame's work")
		}
	}
}

// A swapchain that no longer fits its surface well gives an image all the same: that one is drawn.
func TestASuboptimalImageIsDrawn(t *testing.T) {
	f, w := &fakeSwapchain{signaled: true, acquireErr: vk.SUBOPTIMAL_KHR}, &frameWaits{misses: 1}
	if idx, err := f.next(w); err != nil || idx != 3 || f.signaled || w.misses != 0 {
		t.Fatalf("image %d, %v, the fence left signaled %v, misses %d; want image 3, drawn", idx, err, f.signaled, w.misses)
	}
}

// With every image held by the compositor a frame is skipped, then the swapchain is made anew; no
// wait is without a bound. An image in between starts the count again.
func TestHeldImagesSkipAFrameThenRemakeTheSwapchain(t *testing.T) {
	f, w := &fakeSwapchain{signaled: true, held: true}, &frameWaits{}
	for round := range 3 {
		for miss := 1; miss < imageMisses; miss++ {
			if _, err := f.next(w); !errors.Is(err, errNoFrame) {
				t.Fatalf("round %d, miss %d: %v, want the frame skipped", round, miss, err)
			}
		}
		if _, err := f.next(w); !errors.Is(err, errOutOfDate) {
			t.Fatalf("round %d, miss %d: %v, want the swapchain made anew", round, imageMisses, err)
		}
	}
	f.next(w) // a miss
	f.held = false
	if _, err := f.next(w); err != nil {
		t.Fatal(err)
	}
	f.held, f.signaled = true, true
	if _, err := f.next(w); !errors.Is(err, errNoFrame) {
		t.Fatalf("a miss after an image: %v, want it counted from one", err)
	}
	for _, d := range f.waited {
		if d <= 0 || d > time.Second {
			t.Fatalf("a wait of %v, want a bound the event loop can afford", d)
		}
	}
}

// A GPU that is not done with the last frame skips frames, never touching the swapchain, until it is
// done. A lost device is one.
func TestABusyGPUSkipsFrames(t *testing.T) {
	f, w := &fakeSwapchain{}, &frameWaits{}
	for range 2 * imageMisses {
		if _, err := f.next(w); !errors.Is(err, errNoFrame) {
			t.Fatalf("the GPU busy: %v, want frames skipped", err)
		}
	}
	if len(f.waited) != 2*imageMisses {
		t.Fatalf("%d waits for %d frames: an image was asked for with the last frame's work pending", len(f.waited), 2*imageMisses)
	}
	f.signaled = true
	if _, err := f.next(w); err != nil {
		t.Fatalf("the GPU done: %v", err)
	}
	f.fenceErr = vk.ERROR_DEVICE_LOST
	if _, err := f.next(w); !errors.Is(err, gpu.ErrDeviceLost) {
		t.Fatalf("a lost device: %v", err)
	}
}

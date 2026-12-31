// SPDX-License-Identifier: Unlicense OR MIT

//go:build (linux || freebsd) && !novulkan

package app

import (
	"errors"
	"time"
	"unsafe"

	"github.com/yongjohnlee80/gio/gpu"
	"github.com/yongjohnlee80/gio/internal/vk"
)

type vkContext struct {
	physDev    vk.PhysicalDevice
	inst       vk.Instance
	dev        vk.Device
	queueFam   int
	dmabuf     bool // created with vk.DMABufExtensions
	queue      vk.Queue
	acquireSem vk.Semaphore
	presentSem vk.Semaphore
	fence      vk.Fence

	swchain    vk.Swapchain
	imgs       []vk.Image
	views      []vk.ImageView
	fbos       []vk.Framebuffer
	format     vk.Format
	presentIdx int

	waits frameWaits
}

// The waits for a frame are bounded: the window's event loop makes them. The compositor may hold
// every image of a swapchain for good, when the output they were shown on goes away, and a wait
// with no end then froze the window with everything in it.
const (
	// fenceWait is how long a frame waits for the GPU to be done with the last one.
	fenceWait = 500 * time.Millisecond
	// imageWait is how long a frame waits for an image of the swapchain.
	imageWait = 250 * time.Millisecond
	// imageMisses is how many frames in a row may find no image before the swapchain is made anew.
	imageMisses = 2
)

// frameWaits is the state of a context's waits for its frames.
type frameWaits struct {
	// misses counts the frames in a row that found no image.
	misses int
	// stalled is whether the last frame found the GPU not done with the one before it in time.
	stalled bool
}

// next waits for the last frame's fence, then for an image, and resets the fence once there is an
// image to submit work for, never before: a fence reset with nothing submitted after it is never
// signaled, and the next frame would wait for it. It fails with errNoFrame when the frame is to be
// skipped, and with errOutOfDate when the swapchain is to be made anew.
func (w *frameWaits) next(wait func(time.Duration) error, acquire func(time.Duration) (int, error), reset func()) (int, error) {
	if err := wait(fenceWait); err != nil {
		w.stalled = isTimeout(err)
		if w.stalled {
			return 0, errNoFrame
		}
		return 0, mapErr(err)
	}
	w.stalled = false
	idx, err := acquire(imageWait)
	if isTimeout(err) {
		if w.misses++; w.misses >= imageMisses {
			w.misses = 0
			return 0, errOutOfDate
		}
		return 0, errNoFrame
	}
	if err := mapSurfaceErr(err); err != nil {
		return 0, err
	}
	w.misses = 0
	reset()
	return idx, nil
}

func isTimeout(err error) bool {
	var vkErr vk.Error
	return errors.As(err, &vkErr) && (vkErr == vk.TIMEOUT || vkErr == vk.NOT_READY)
}

func newVulkanContext(inst vk.Instance, surf vk.Surface) (*vkContext, error) {
	physDev, qFam, err := vk.ChoosePhysicalDevice(inst, surf)
	if err != nil {
		return nil, err
	}
	exts := []string{"VK_KHR_swapchain"}
	dmabuf := vk.SupportsDMABufImport(physDev)
	if dmabuf {
		exts = append(exts, vk.DMABufExtensions...)
	}
	dev, err := vk.CreateDeviceAndQueue(physDev, qFam, exts...)
	if err != nil {
		return nil, err
	}
	acquireSem, err := vk.CreateSemaphore(dev)
	if err != nil {
		vk.DestroyDevice(dev)
		return nil, err
	}
	presentSem, err := vk.CreateSemaphore(dev)
	if err != nil {
		vk.DestroySemaphore(dev, acquireSem)
		vk.DestroyDevice(dev)
		return nil, err
	}
	fence, err := vk.CreateFence(dev, vk.FENCE_CREATE_SIGNALED_BIT)
	if err != nil {
		vk.DestroySemaphore(dev, presentSem)
		vk.DestroySemaphore(dev, acquireSem)
		vk.DestroyDevice(dev)
		return nil, err
	}
	c := &vkContext{
		physDev:    physDev,
		inst:       inst,
		dev:        dev,
		queueFam:   qFam,
		dmabuf:     dmabuf,
		queue:      vk.GetDeviceQueue(dev, qFam, 0),
		acquireSem: acquireSem,
		presentSem: presentSem,
		fence:      fence,
	}
	return c, nil
}

func (c *vkContext) RenderTarget() (gpu.RenderTarget, error) {
	imgIdx, err := c.waits.next(
		func(d time.Duration) error { return vk.WaitForFencesTimeout(c.dev, d, c.fence) },
		func(d time.Duration) (int, error) {
			return vk.AcquireNextImage(c.dev, c.swchain, d, c.acquireSem, 0)
		},
		func() { vk.ResetFences(c.dev, c.fence) })
	if err != nil {
		return nil, err
	}
	c.presentIdx = imgIdx
	return gpu.VulkanRenderTarget{
		WaitSem:     uint64(c.acquireSem),
		SignalSem:   uint64(c.presentSem),
		Fence:       uint64(c.fence),
		Framebuffer: uint64(c.fbos[imgIdx]),
		Image:       uint64(c.imgs[imgIdx]),
	}, nil
}

// Stalled is whether the GPU was not done with a frame in time, so that a wait for it to be idle,
// which releasing the context is, may not end.
func (c *vkContext) Stalled() bool {
	return c.waits.stalled && isTimeout(vk.WaitForFencesTimeout(c.dev, fenceWait, c.fence))
}

func (c *vkContext) api() gpu.API {
	return gpu.Vulkan{
		PhysDevice:  unsafe.Pointer(c.physDev),
		Device:      unsafe.Pointer(c.dev),
		Format:      int(c.format),
		QueueFamily: c.queueFam,
		QueueIndex:  0,
		DMABuf:      c.dmabuf,
	}
}

func mapErr(err error) error {
	var vkErr vk.Error
	if errors.As(err, &vkErr) && vkErr == vk.ERROR_DEVICE_LOST {
		return gpu.ErrDeviceLost
	}
	return err
}

func mapSurfaceErr(err error) error {
	var vkErr vk.Error
	if !errors.As(err, &vkErr) {
		return err
	}
	switch {
	case vkErr == vk.SUBOPTIMAL_KHR:
		// Android reports VK_SUBOPTIMAL_KHR when presenting to a rotated
		// swapchain (preTransform != currentTransform). However, we don't
		// support transforming the output ourselves, so we'll live with it.
		return nil
	case vkErr == vk.ERROR_OUT_OF_DATE_KHR:
		return errOutOfDate
	case vkErr == vk.ERROR_SURFACE_LOST_KHR:
		// Treating a lost surface as a lost device isn't accurate, but
		// probably not worth optimizing.
		return gpu.ErrDeviceLost
	}
	return mapErr(err)
}

func (c *vkContext) release() {
	vk.DeviceWaitIdle(c.dev)

	c.destroySwapchain()
	vk.DestroyFence(c.dev, c.fence)
	vk.DestroySemaphore(c.dev, c.acquireSem)
	vk.DestroySemaphore(c.dev, c.presentSem)
	vk.DestroyDevice(c.dev)
	*c = vkContext{}
}

func (c *vkContext) present() error {
	return mapSurfaceErr(vk.PresentQueue(c.queue, c.swchain, c.presentSem, c.presentIdx))
}

func (c *vkContext) destroyImageViews() {
	for _, f := range c.fbos {
		vk.DestroyFramebuffer(c.dev, f)
	}
	c.fbos = nil
	for _, view := range c.views {
		vk.DestroyImageView(c.dev, view)
	}
	c.views = nil
}

func (c *vkContext) destroySwapchain() {
	vk.DeviceWaitIdle(c.dev)

	c.destroyImageViews()
	if c.swchain != 0 {
		vk.DestroySwapchain(c.dev, c.swchain)
		c.swchain = 0
	}
}

func (c *vkContext) refresh(surf vk.Surface, width, height int) error {
	if err := vk.WaitForFencesTimeout(c.dev, fenceWait, c.fence); isTimeout(err) {
		c.waits.stalled = true
		return errNoFrame
	}
	vk.DeviceWaitIdle(c.dev)

	c.destroyImageViews()
	// Check whether size is valid. That's needed on X11, where ConfigureNotify
	// is not always synchronized with the window extent.
	caps, err := vk.GetPhysicalDeviceSurfaceCapabilities(c.physDev, surf)
	if err != nil {
		return err
	}
	minExt, maxExt := vk.SurfaceCapabilitiesMinExtent(caps), vk.SurfaceCapabilitiesMaxExtent(caps)
	if width < minExt.X || maxExt.X < width || height < minExt.Y || maxExt.Y < height {
		return errOutOfDate
	}
	swchain, imgs, format, err := vk.CreateSwapchain(c.physDev, c.dev, surf, width, height, c.swchain)
	if c.swchain != 0 {
		vk.DestroySwapchain(c.dev, c.swchain)
		c.swchain = 0
	}
	if err := mapSurfaceErr(err); err != nil {
		return err
	}
	c.swchain = swchain
	c.imgs = imgs
	c.format = format
	pass, err := vk.CreateRenderPass(
		c.dev,
		format,
		vk.ATTACHMENT_LOAD_OP_CLEAR,
		vk.IMAGE_LAYOUT_UNDEFINED,
		vk.IMAGE_LAYOUT_PRESENT_SRC_KHR,
		nil,
	)
	if err := mapErr(err); err != nil {
		return err
	}
	defer vk.DestroyRenderPass(c.dev, pass)
	for _, img := range imgs {
		view, err := vk.CreateImageView(c.dev, img, format)
		if err := mapErr(err); err != nil {
			return err
		}
		c.views = append(c.views, view)
		fbo, err := vk.CreateFramebuffer(c.dev, pass, view, width, height)
		if err := mapErr(err); err != nil {
			return err
		}
		c.fbos = append(c.fbos, fbo)
	}
	return nil
}

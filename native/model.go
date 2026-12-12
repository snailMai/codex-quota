package main

import (
	"context"
	"regexp"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// These slots and property IDs come from the Windows SDK UIAutomationClient interfaces.
const (
	findAllSlot                = 6
	getCurrentNameSlot         = 23
	getCurrentBoundingRectSlot = 43
	elementArrayLengthSlot     = 3
	elementArrayGetSlot        = 4
	isOffscreenProperty        = 30022
	variantBool                = 11
)

var modelButtonName = regexp.MustCompile(`(?i)^GPT\s*[-–.]?\s*\d`)

type modelRequest struct {
	ctx   context.Context
	host  uintptr
	reply chan rect
}

func (r *quotaReader) modelButton(request modelRequest) rect {
	if r.modelCondition == nil {
		button, err := r.propertyCondition(controlTypeProperty, automationVariant{kind: variantInt32, data: buttonControlType})
		if err != nil {
			return rect{}
		}
		defer button.release()
		visible, err := r.propertyCondition(isOffscreenProperty, automationVariant{kind: variantBool})
		if err != nil {
			return rect{}
		}
		defer visible.release()
		status, _, _ := syscall.SyscallN(r.automation.vtable[createAndConditionSlot], pointer(r.automation),
			pointer(button), pointer(visible), pointer(&r.modelCondition))
		if int32(status) < 0 || r.modelCondition == nil {
			return rect{}
		}
	}
	var root *automationObject
	status, _, _ := syscall.SyscallN(r.automation.vtable[elementFromHandleSlot], pointer(r.automation), request.host, pointer(&root))
	if int32(status) < 0 || root == nil {
		return rect{}
	}
	defer root.release()
	var buttons *automationObject
	status, _, _ = syscall.SyscallN(root.vtable[findAllSlot], pointer(root), treeScopeDescendants, pointer(r.modelCondition), pointer(&buttons))
	if int32(status) < 0 || buttons == nil {
		return rect{}
	}
	defer buttons.release()
	var count int32
	status, _, _ = syscall.SyscallN(buttons.vtable[elementArrayLengthSlot], pointer(buttons), pointer(&count))
	if int32(status) < 0 || count > 512 {
		return rect{}
	}
	size, ok := clientGeometry(request.host)
	var origin point
	converted, _, _ := clientToScreen.Call(request.host, pointer(&origin))
	if !ok || converted == 0 {
		return rect{}
	}
	var match rect
	for i := int32(0); i < count && request.ctx.Err() == nil; i++ {
		var button *automationObject
		status, _, _ = syscall.SyscallN(buttons.vtable[elementArrayGetSlot], pointer(buttons), uintptr(i), pointer(&button))
		if int32(status) < 0 || button == nil {
			continue
		}
		bounds := readModelButton(button)
		button.release()
		bounds = rect{bounds.Left - origin.X, bounds.Top - origin.Y, bounds.Right - origin.X, bounds.Bottom - origin.Y}
		if !isComposerModel(bounds, size) {
			continue
		}
		if match != (rect{}) {
			return rect{}
		}
		match = bounds
	}
	var currentOrigin point
	converted, _, _ = clientToScreen.Call(request.host, pointer(&currentOrigin))
	if request.ctx.Err() != nil || converted == 0 || currentOrigin != origin {
		return rect{}
	}
	return match
}

func readModelButton(button *automationObject) rect {
	var name *uint16
	status, _, _ := syscall.SyscallN(button.vtable[getCurrentNameSlot], pointer(button), pointer(&name))
	if name == nil {
		return rect{}
	}
	defer freeBSTR.Call(pointer(name))
	length, _, _ := bstrLen.Call(pointer(name))
	if int32(status) < 0 || length > 128 || !modelButtonName.MatchString(syscall.UTF16ToString(unsafe.Slice(name, int(length)))) {
		return rect{}
	}
	var bounds rect
	status, _, _ = syscall.SyscallN(button.vtable[getCurrentBoundingRectSlot], pointer(button), pointer(&bounds))
	if int32(status) < 0 {
		return rect{}
	}
	return bounds
}

func isComposerModel(bounds rect, size geometry) bool {
	dip := func(value int32) int32 { return (value*int32(size.DPI) + 48) / 96 }
	width, height := bounds.Right-bounds.Left, bounds.Bottom-bounds.Top
	return size.DPI > 0 && bounds.Left >= 0 && bounds.Right <= size.Width &&
		bounds.Top >= max(0, size.Height-dip(135)) && bounds.Bottom <= size.Height &&
		width >= dip(20) && width <= dip(420) && height >= dip(12) && height <= dip(68)
}

func locateModelButton(ctx context.Context, models chan<- modelRequest, host uintptr, size geometry) placement {
	if models == nil {
		return placement{}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	reply := make(chan rect, 1)
	select {
	case models <- modelRequest{ctx: ctx, host: host, reply: reply}:
	case <-ctx.Done():
		return placement{}
	}
	select {
	case bounds := <-reply:
		return placeBesideModel(host, size, bounds)
	case <-ctx.Done():
		return placement{}
	}
}

func placeBesideModel(host uintptr, size geometry, bounds rect) placement {
	if !isComposerModel(bounds, size) {
		return placement{}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previousDPI, _, _ := setDPI.Call(^uintptr(3))
	if previousDPI != 0 {
		defer setDPI.Call(previousDPI)
	}
	var probe screenProbe
	defer probe.close()
	dip := func(value int32) int32 { return (value*int32(size.DPI) + 48) / 96 }
	center := (bounds.Top + bounds.Bottom) / 2
	height, top := dip(20), center-dip(10)
	for _, gap := range []int32{9, 24} {
		right := bounds.Left - dip(gap)
		for _, logicalWidth := range []int32{340, 184} {
			width := dip(logicalWidth)
			p := placement{
				X: right - width, Y: top, Width: width, Height: height, Dates: logicalWidth == 340,
				AnchorX: bounds.Left, AnchorY: bounds.Top, AnchorWidth: bounds.Right - bounds.Left, AnchorHeight: bounds.Bottom - bounds.Top,
			}
			if !p.valid(size) {
				continue
			}
			pixels := probe.capture(host, rect{p.X, top, right + 1, top + height})
			if pixels == nil {
				continue
			}
			background := pixels[(center-top)*(width+1)+width]
			if !stripAreaClear(pixels, width+1, height, background) {
				continue
			}
			p.Background = (background & 0xff00) | (background&0xff)<<16 | (background>>16)&0xff
			return p
		}
	}
	return placement{}
}

func stripAreaClear(pixels []uint32, stride, height int32, background uint32) bool {
	abs := func(value int32) int32 { return max(value, -value) }
	for y := int32(1); y < height-1; y += 3 {
		for x := int32(0); x < stride-1; x += 3 {
			pixel := pixels[y*stride+x]
			distance := abs(int32(pixel&0xff)-int32(background&0xff)) +
				abs(int32(pixel>>8&0xff)-int32(background>>8&0xff)) +
				abs(int32(pixel>>16&0xff)-int32(background>>16&0xff))
			if distance > 70 {
				return false
			}
		}
	}
	return true
}

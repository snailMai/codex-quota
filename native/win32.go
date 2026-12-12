package main

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	user              = syscall.NewLazyDLL("user32.dll")
	gdi               = syscall.NewLazyDLL("gdi32.dll")
	kernel            = syscall.NewLazyDLL("kernel32.dll")
	getForeground     = user.NewProc("GetForegroundWindow")
	enumWindows       = user.NewProc("EnumWindows")
	getClassName      = user.NewProc("GetClassNameW")
	getWindowPID      = user.NewProc("GetWindowThreadProcessId")
	isIconic          = user.NewProc("IsIconic")
	isWindow          = user.NewProc("IsWindow")
	isVisible         = user.NewProc("IsWindowVisible")
	getClientRect     = user.NewProc("GetClientRect")
	clientToScreen    = user.NewProc("ClientToScreen")
	getDPI            = user.NewProc("GetDpiForWindow")
	setDPI            = user.NewProc("SetThreadDpiAwarenessContext")
	windowAt          = user.NewProc("WindowFromPoint")
	getAncestor       = user.NewProc("GetAncestor")
	getDC             = user.NewProc("GetDC")
	releaseDC         = user.NewProc("ReleaseDC")
	createWindow      = user.NewProc("CreateWindowExW")
	registerClass     = user.NewProc("RegisterClassExW")
	windowDefault     = user.NewProc("DefWindowProcW")
	setLayerAlpha     = user.NewProc("SetLayeredWindowAttributes")
	setWindowPos      = user.NewProc("SetWindowPos")
	hideWindow        = user.NewProc("ShowWindow")
	destroyWindow     = user.NewProc("DestroyWindow")
	invalidate        = user.NewProc("InvalidateRect")
	peekMessage       = user.NewProc("PeekMessageW")
	dispatchMessage   = user.NewProc("DispatchMessageW")
	waitForInput      = user.NewProc("MsgWaitForMultipleObjectsEx")
	beginPaint        = user.NewProc("BeginPaint")
	endPaint          = user.NewProc("EndPaint")
	fillRect          = user.NewProc("FillRect")
	getModuleHandle   = kernel.NewProc("GetModuleHandleW")
	createMutex       = kernel.NewProc("CreateMutexW")
	openProcess       = kernel.NewProc("OpenProcess")
	processName       = kernel.NewProc("QueryFullProcessImageNameW")
	createDC          = gdi.NewProc("CreateCompatibleDC")
	deleteDC          = gdi.NewProc("DeleteDC")
	createDIB         = gdi.NewProc("CreateDIBSection")
	bitBlt            = gdi.NewProc("BitBlt")
	selectObject      = gdi.NewProc("SelectObject")
	deleteObject      = gdi.NewProc("DeleteObject")
	brush             = gdi.NewProc("CreateSolidBrush")
	pen               = gdi.NewProc("CreatePen")
	stock             = gdi.NewProc("GetStockObject")
	createFont        = gdi.NewProc("CreateFontW")
	setTextColor      = gdi.NewProc("SetTextColor")
	setBackgroundMode = gdi.NewProc("SetBkMode")
	textExtent        = gdi.NewProc("GetTextExtentPoint32W")
	textOut           = gdi.NewProc("TextOutW")
	ellipse           = gdi.NewProc("Ellipse")
	arc               = gdi.NewProc("Arc")
	setArcDirection   = gdi.NewProc("SetArcDirection")
)

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }
type geometry struct {
	Width, Height int32
	DPI           uint32
}

func u16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}
func pointer[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }
func yes(p *syscall.LazyProc, hwnd uintptr) bool {
	r, _, _ := p.Call(hwnd)
	return r != 0
}

func appAt(hwnd uintptr) string {
	if hwnd == 0 || !yes(isVisible, hwnd) {
		return ""
	}
	var class [32]uint16
	getClassName.Call(hwnd, pointer(&class[0]), uintptr(len(class)))
	if syscall.UTF16ToString(class[:]) != "Chrome_WidgetWin_1" {
		return ""
	}
	var pid uint32
	getWindowPID.Call(hwnd, pointer(&pid))
	process, _, _ := openProcess.Call(0x1000, 0, uintptr(pid))
	if process == 0 {
		return ""
	}
	defer syscall.CloseHandle(syscall.Handle(process))
	var path [1024]uint16
	length := uint32(len(path))
	r, _, _ := processName.Call(process, 0, pointer(&path[0]), pointer(&length))
	if r == 0 {
		return ""
	}
	exe := syscall.UTF16ToString(path[:length])
	switch strings.ToLower(filepath.Base(exe)) {
	case "chatgpt.exe", "codex.exe":
		return exe
	}
	return ""
}

var enumeratedHost uintptr
var enumeratedPath string
var chooseWindow = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	if exe := appAt(hwnd); exe != "" {
		enumeratedHost, enumeratedPath = hwnd, exe
		return 0
	}
	return 1
})

func findHost(previous uintptr, previousPath string) (uintptr, string) {
	active, _, _ := getForeground.Call()
	if active == previous && previous != 0 && yes(isVisible, previous) {
		return previous, previousPath
	}
	if exe := appAt(active); exe != "" {
		return active, exe
	}
	if previous != 0 && yes(isWindow, previous) && yes(isVisible, previous) {
		return previous, previousPath
	}
	enumeratedHost, enumeratedPath = 0, ""
	enumWindows.Call(chooseWindow, 0)
	return enumeratedHost, enumeratedPath
}

func clientGeometry(hwnd uintptr) (geometry, bool) {
	var r rect
	ok, _, _ := getClientRect.Call(hwnd, pointer(&r))
	dpi, _, _ := getDPI.Call(hwnd)
	return geometry{r.Right, r.Bottom, uint32(dpi)}, ok != 0 && dpi > 0 && r.Right > 0 && r.Bottom > 0
}

// The DIB is reused for the small patch that contains the model label.
type screenProbe struct {
	dc, bitmap, previous uintptr
	bits                 unsafe.Pointer
	width, height        int32
	failure              string
}
type bitmapHeader struct {
	Size                   uint32
	Width, Height          int32
	Planes, Bits           uint16
	Compression, ImageSize uint32
	XPixels, YPixels       int32
	Colors, Important      uint32
}

func (p *screenProbe) close() {
	if p.bitmap != 0 {
		selectObject.Call(p.dc, p.previous)
		deleteObject.Call(p.bitmap)
	}
	if p.dc != 0 {
		deleteDC.Call(p.dc)
	}
	*p = screenProbe{}
}

func (p *screenProbe) capture(hwnd uintptr, area rect) []uint32 {
	p.failure = ""
	w, h := area.Right-area.Left, area.Bottom-area.Top
	if w < 1 || h < 1 || w > 1600 || h > 320 {
		p.failure = "invalid capture area"
		return nil
	}
	origin := point{area.Left, area.Top}
	ok, _, _ := clientToScreen.Call(hwnd, pointer(&origin))
	if ok == 0 {
		p.failure = "client-to-screen conversion failed"
		return nil
	}
	inset := min(int32(10), w/4)
	for _, x := range []int32{inset, w / 2, w - 1 - inset} {
		pt := uint64(uint32(origin.X+x)) | uint64(uint32(origin.Y+h/2))<<32
		actual, _, _ := windowAt.Call(uintptr(pt))
		root, _, _ := getAncestor.Call(actual, 2)
		if root != hwnd {
			p.failure = fmt.Sprintf("capture covered at %d,%d by window %d", origin.X+x, origin.Y+h/2, root)
			return nil
		}
	}
	screen, _, _ := getDC.Call(0)
	if screen == 0 {
		p.failure = "screen DC unavailable"
		return nil
	}
	defer releaseDC.Call(0, screen)
	if p.width != w || p.height != h {
		p.close()
		p.dc, _, _ = createDC.Call(screen)
		if p.dc == 0 {
			p.failure = "capture DC creation failed"
			return nil
		}
		header := bitmapHeader{Size: 40, Width: w, Height: -h, Planes: 1, Bits: 32}
		p.bitmap, _, _ = createDIB.Call(screen, pointer(&header), 0, pointer(&p.bits), 0, 0)
		if p.bitmap == 0 || p.bits == nil {
			p.close()
			p.failure = "capture bitmap creation failed"
			return nil
		}
		p.previous, _, _ = selectObject.Call(p.dc, p.bitmap)
		p.width, p.height = w, h
	}
	ok, _, _ = bitBlt.Call(p.dc, 0, 0, uintptr(w), uintptr(h), screen, uintptr(origin.X), uintptr(origin.Y), 0x00CC0020)
	if ok == 0 {
		p.failure = "screen copy failed"
		return nil
	}
	return unsafe.Slice((*uint32)(p.bits), int(w*h))
}

func (p *screenProbe) fingerprint(hwnd uintptr, area rect) (uint32, bool) {
	pixels := p.capture(hwnd, area)
	if pixels == nil {
		return 0, false
	}
	w, h := p.width, p.height
	hash := uint32(2166136261)
	for y := int32(0); y < h; y += 3 {
		for x := int32(0); x < w; x += 3 {
			hash = (hash ^ (pixels[y*w+x] & 0xffffff)) * 16777619
		}
	}
	return hash, true
}

type placement struct {
	X, Y, Width, Height                         int32
	Dates                                       bool
	Background                                  uint32
	AnchorX, AnchorY, AnchorWidth, AnchorHeight int32
}

func (p placement) probeArea() rect {
	return rect{p.AnchorX, p.AnchorY, p.AnchorX + p.AnchorWidth, p.AnchorY + p.AnchorHeight}
}
func (p placement) valid(size geometry) bool {
	a := p.probeArea()
	return p.X >= 0 && p.Y >= 0 && p.Width > 0 && p.Height > 0 &&
		p.Width <= size.Width-p.X && p.Height <= size.Height-p.Y &&
		a.Left >= 0 && a.Top >= 0 && a.Right <= size.Width && a.Bottom <= size.Height &&
		a.Left < a.Right && a.Top < a.Bottom && p.X+p.Width <= a.Left
}

type windowClass struct {
	Size, Style                                               uint32
	Callback                                                  uintptr
	ClassExtra, WindowExtra                                   int32
	Instance, Icon, Cursor, Background, Menu, Name, SmallIcon uintptr
}
type winMessage struct {
	Window         uintptr
	Kind           uint32
	WParam, LParam uintptr
	Time           uint32
	Point          point
	Private        uint32
}
type paintInfo struct {
	DC                   uintptr
	Erase                int32
	Area                 rect
	Restore, Incremental int32
	Reserved             [32]byte
}

var rendered overlay

type overlay struct {
	hwnd, host, font uintptr
	position         placement
	dpi              uint32
	value            quotas
}

func drawQuota(hwnd, message, wparam, lparam uintptr) uintptr {
	switch message {
	case 0x84: // WM_NCHITTEST
		return ^uintptr(0)
	case 0x14: // WM_ERASEBKGND
		return 1
	case 0x0F: // WM_PAINT
		var paint paintInfo
		dc, _, _ := beginPaint.Call(hwnd, pointer(&paint))
		if dc != 0 {
			rendered.draw(dc)
		}
		endPaint.Call(hwnd, pointer(&paint))
		return 0
	}
	r, _, _ := windowDefault.Call(hwnd, message, wparam, lparam)
	return r
}

func registerOverlay() (uintptr, error) {
	instance, _, _ := getModuleHandle.Call(0)
	name := u16("CodexQuotaStrip")
	class := windowClass{Instance: instance, Callback: syscall.NewCallback(drawQuota), Name: pointer(name)}
	class.Size = uint32(unsafe.Sizeof(class))
	r, _, err := registerClass.Call(pointer(&class))
	runtime.KeepAlive(name)
	if r == 0 {
		return 0, err
	}
	return instance, nil
}

func (o *overlay) show(host, instance uintptr, p placement, dpi uint32, value quotas) error {
	if o.host != host {
		o.close()
	}
	if o.font == 0 || o.dpi != dpi {
		if o.font != 0 {
			deleteObject.Call(o.font)
		}
		o.font, _, _ = createFont.Call(uintptr(-int32(11*dpi/96)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, pointer(u16("Segoe UI")))
	}
	o.host, o.position, o.dpi, o.value = host, p, dpi, value
	if o.hwnd == 0 {
		h, _, err := createWindow.Call(0x08080000, pointer(u16("CodexQuotaStrip")), pointer(u16("Codex Quota")),
			0x40000000, 0, 0, 0, 0, host, 0, instance, 0)
		if h == 0 {
			return err
		}
		o.hwnd = h
		setLayerAlpha.Call(h, 0, 255, 2)
	}
	ok, _, err := setWindowPos.Call(o.hwnd, 0, uintptr(p.X), uintptr(p.Y), uintptr(p.Width), uintptr(p.Height), 0x50)
	if ok == 0 {
		return err
	}
	invalidate.Call(o.hwnd, 0, 0)
	return nil
}

func (o *overlay) hide() {
	if o.hwnd != 0 {
		hideWindow.Call(o.hwnd, 0)
	}
}

func (o *overlay) close() {
	if o.hwnd != 0 {
		destroyWindow.Call(o.hwnd)
	}
	if o.font != 0 {
		deleteObject.Call(o.font)
	}
	*o = overlay{}
}

func resetLabel(resetAt int64, format string) string {
	if resetAt <= 0 {
		return "--"
	}
	return time.Unix(resetAt, 0).Local().Format(format)
}

func (o *overlay) draw(dc uintptr) {
	p := o.position
	background, _, _ := brush.Call(uintptr(p.Background))
	area := rect{0, 0, p.Width, p.Height}
	fillRect.Call(dc, pointer(&area), background)
	deleteObject.Call(background)
	ink, trackColor := uintptr(0x3a3a37), uintptr(0xdcdcdc)
	if (p.Background&255)+(p.Background>>8&255)+(p.Background>>16&255) < 384 {
		ink, trackColor = 0xf5f5f5, 0x696969
	}
	previousFont, _, _ := selectObject.Call(dc, o.font)
	defer selectObject.Call(dc, previousFont)
	hollow, _, _ := stock.Call(5)
	previousBrush, _, _ := selectObject.Call(dc, hollow)
	defer selectObject.Call(dc, previousBrush)
	setTextColor.Call(dc, ink)
	setBackgroundMode.Call(dc, 1)
	setArcDirection.Call(dc, 2)
	s := int32(o.dpi)
	right := p.Width - 2*s/96
	drawText := func(text string) {
		chars, _ := syscall.UTF16FromString(text)
		var size point
		textExtent.Call(dc, pointer(&chars[0]), uintptr(len(chars)-1), pointer(&size))
		right -= size.X
		textOut.Call(dc, uintptr(right), uintptr((p.Height-size.Y)/2), pointer(&chars[0]), uintptr(len(chars)-1))
	}
	for _, item := range []struct {
		Name, ResetFormat string
		Window            quotaWindow
	}{{"Weekly", "01/02 15:04", o.value.Weekly}, {"5-hour", "15:04", o.value.Five}} {
		percent, valid := item.Window.percent, item.Window.valid
		label := item.Name + " · --"
		if valid {
			label = fmt.Sprintf("%s · %d%%", item.Name, percent)
		}
		if p.Dates {
			label += " " + resetLabel(item.Window.resetAt, item.ResetFormat)
		}
		drawText(label)
		right -= 12 * s / 96
		radius := max(int32(2), 4*s/96)
		cx, cy := right+radius, p.Height/2
		track, _, _ := pen.Call(0, uintptr(max(int32(1), s/80)), trackColor)
		active, _, _ := pen.Call(0, uintptr(max(int32(1), s/80)), 0x71a640)
		old, _, _ := selectObject.Call(dc, track)
		ellipse.Call(dc, uintptr(cx-radius), uintptr(cy-radius), uintptr(cx+radius), uintptr(cy+radius))
		if valid && percent > 0 {
			selectObject.Call(dc, active)
			if percent >= 100 {
				ellipse.Call(dc, uintptr(cx-radius), uintptr(cy-radius), uintptr(cx+radius), uintptr(cy+radius))
			} else {
				a := float64(percent) * math.Pi / 50
				x := cx + int32(math.Round(float64(radius)*math.Sin(a)))
				y := cy - int32(math.Round(float64(radius)*math.Cos(a)))
				if x != cx || y != cy-radius {
					arc.Call(dc, uintptr(cx-radius), uintptr(cy-radius), uintptr(cx+radius), uintptr(cy+radius), uintptr(cx), uintptr(cy-radius), uintptr(x), uintptr(y))
				}
			}
		}
		selectObject.Call(dc, old)
		deleteObject.Call(track)
		deleteObject.Call(active)
		if item.Name == "Weekly" {
			drawText(" -- ")
		}
	}
}

func pump() {
	var event winMessage
	for {
		ok, _, _ := peekMessage.Call(pointer(&event), 0, 0, 0, 1)
		if ok == 0 {
			return
		}
		dispatchMessage.Call(pointer(&event))
	}
}

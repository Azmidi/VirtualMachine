//go:build windows

package platform

import (
	"errors"
	"image"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	pGetDC                         = user32.NewProc("GetDC")
	pReleaseDC                     = user32.NewProc("ReleaseDC")
	pGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	pSendInput                     = user32.NewProc("SendInput")
	pMapVirtualKeyW                = user32.NewProc("MapVirtualKeyW")
	pGetCursorInfo                 = user32.NewProc("GetCursorInfo")
	pGetIconInfo                   = user32.NewProc("GetIconInfo")
	pDrawIconEx                    = user32.NewProc("DrawIconEx")
	pSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")

	pCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pSelectObject           = gdi32.NewProc("SelectObject")
	pBitBlt                 = gdi32.NewProc("BitBlt")
	pGetDIBits              = gdi32.NewProc("GetDIBits")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pDeleteDC               = gdi32.NewProc("DeleteDC")
)

const (
	smCxScreen = 0
	smCyScreen = 1
	srcCopy    = 0x00CC0020
	captureBlt = 0x40000000
	diNormal   = 3

	inputMouse    = 0
	inputKeyboard = 1

	mMove       = 0x0001
	mLeftDown   = 0x0002
	mLeftUp     = 0x0004
	mRightDown  = 0x0008
	mRightUp    = 0x0010
	mMiddleDown = 0x0020
	mMiddleUp   = 0x0040
	mWheel      = 0x0800
	mHWheel     = 0x1000
	mAbsolute   = 0x8000

	kExtended = 0x0001
	kKeyUp    = 0x0002
	kUnicode  = 0x0004
)

// INPUT layout for 64-bit Windows: type(4) + pad(4) + union(32) = 40 bytes.
type mouseInput struct {
	dx, dy    int32
	mouseData uint32
	flags     uint32
	time      uint32
	extra     uintptr
}

type keybdInput struct {
	vk, scan uint16
	flags    uint32
	time     uint32
	extra    uintptr
	_        [8]byte
}

type mouseINPUT struct {
	typ uint32
	_   uint32
	mi  mouseInput
}

type keybdINPUT struct {
	typ uint32
	_   uint32
	ki  keybdInput
}

func init() {
	if unsafe.Sizeof(mouseINPUT{}) != 40 || unsafe.Sizeof(keybdINPUT{}) != 40 {
		panic("unexpected INPUT size; build for amd64 or arm64")
	}
}

type point struct{ x, y int32 }

type cursorInfo struct {
	cbSize  uint32
	flags   uint32
	hCursor uintptr
	pos     point
}

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

type bitmapInfoHeader struct {
	size          uint32
	width         int32
	height        int32
	planes        uint16
	bitCount      uint16
	compression   uint32
	sizeImage     uint32
	xPelsPerMeter int32
	yPelsPerMeter int32
	clrUsed       uint32
	clrImportant  uint32
}

type winDesktop struct {
	mu    sync.Mutex
	memDC uintptr
	bmp   uintptr
	w, h  int
	buf   []byte
	priv  privacy
	cam   camera
}

// New returns the desktop of the current interactive session.
func New() (Desktop, error) {
	// Per-monitor DPI awareness so coordinates are real pixels, not scaled ones.
	if pSetProcessDpiAwarenessContext.Find() == nil {
		pSetProcessDpiAwarenessContext.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	} else {
		pSetProcessDPIAware.Call()
	}
	return &winDesktop{}, nil
}

func screenSize() (int, int) {
	w, _, _ := pGetSystemMetrics.Call(smCxScreen)
	h, _, _ := pGetSystemMetrics.Call(smCyScreen)
	return int(w), int(h)
}

func (d *winDesktop) Capture() (*image.RGBA, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	w, h := screenSize()
	if w <= 0 || h <= 0 {
		return nil, errors.New("no screen")
	}
	screenDC, _, _ := pGetDC.Call(0)
	if screenDC == 0 {
		return nil, errors.New("GetDC failed")
	}
	defer pReleaseDC.Call(0, screenDC)

	if d.memDC == 0 || w != d.w || h != d.h {
		d.free()
		d.memDC, _, _ = pCreateCompatibleDC.Call(screenDC)
		d.bmp, _, _ = pCreateCompatibleBitmap.Call(screenDC, uintptr(w), uintptr(h))
		if d.memDC == 0 || d.bmp == 0 {
			d.free()
			return nil, errors.New("could not allocate capture bitmap")
		}
		pSelectObject.Call(d.memDC, d.bmp)
		d.w, d.h = w, h
		d.buf = make([]byte, w*h*4)
	}

	r, _, _ := pBitBlt.Call(d.memDC, 0, 0, uintptr(w), uintptr(h), screenDC, 0, 0, srcCopy|captureBlt)
	if r == 0 {
		return nil, errors.New("BitBlt failed (screen locked or secure desktop?)")
	}
	drawCursor(d.memDC)

	hdr := bitmapInfoHeader{size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), width: int32(w), height: -int32(h), planes: 1, bitCount: 32}
	var bi [unsafe.Sizeof(bitmapInfoHeader{}) + 16]byte
	*(*bitmapInfoHeader)(unsafe.Pointer(&bi[0])) = hdr
	n, _, _ := pGetDIBits.Call(d.memDC, d.bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&d.buf[0])), uintptr(unsafe.Pointer(&bi[0])), 0)
	if n == 0 {
		return nil, errors.New("GetDIBits failed")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	src, dst := d.buf, img.Pix
	for i := 0; i < len(src); i += 4 { // BGRA -> RGBA
		dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 255
	}
	return img, nil
}

func drawCursor(dc uintptr) {
	ci := cursorInfo{cbSize: uint32(unsafe.Sizeof(cursorInfo{}))}
	if r, _, _ := pGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r == 0 || ci.flags&1 == 0 || ci.hCursor == 0 {
		return
	}
	var ii iconInfo
	x, y := ci.pos.x, ci.pos.y
	if r, _, _ := pGetIconInfo.Call(ci.hCursor, uintptr(unsafe.Pointer(&ii))); r != 0 {
		x -= int32(ii.xHotspot)
		y -= int32(ii.yHotspot)
		if ii.hbmMask != 0 {
			pDeleteObject.Call(ii.hbmMask)
		}
		if ii.hbmColor != 0 {
			pDeleteObject.Call(ii.hbmColor)
		}
	}
	pDrawIconEx.Call(dc, uintptr(x), uintptr(y), ci.hCursor, 0, 0, 0, 0, diNormal)
}

func (d *winDesktop) free() {
	if d.bmp != 0 {
		pDeleteObject.Call(d.bmp)
		d.bmp = 0
	}
	if d.memDC != 0 {
		pDeleteDC.Call(d.memDC)
		d.memDC = 0
	}
}

func sendMouse(mi mouseInput) {
	in := mouseINPUT{typ: inputMouse, mi: mi}
	pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func sendKey(ki keybdInput) {
	in := keybdINPUT{typ: inputKeyboard, ki: ki}
	pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (d *winDesktop) MouseMove(nx, ny float64) {
	sendMouse(mouseInput{dx: int32(clamp01(nx) * 65535), dy: int32(clamp01(ny) * 65535), flags: mMove | mAbsolute})
}

func (d *winDesktop) MouseButton(btn int, down bool) {
	var f uint32
	switch btn {
	case 0:
		f = mLeftUp
		if down {
			f = mLeftDown
		}
	case 1:
		f = mMiddleUp
		if down {
			f = mMiddleDown
		}
	case 2:
		f = mRightUp
		if down {
			f = mRightDown
		}
	default:
		return
	}
	sendMouse(mouseInput{flags: f})
}

func (d *winDesktop) Wheel(dx, dy int) {
	if dy != 0 {
		sendMouse(mouseInput{mouseData: uint32(int32(dy)), flags: mWheel})
	}
	if dx != 0 {
		sendMouse(mouseInput{mouseData: uint32(int32(dx)), flags: mHWheel})
	}
}

var extendedVK = map[uint16]bool{
	0x21: true, 0x22: true, 0x23: true, 0x24: true, // PgUp PgDn End Home
	0x25: true, 0x26: true, 0x27: true, 0x28: true, // arrows
	0x2C: true, 0x2D: true, 0x2E: true, // PrintScreen Insert Delete
	0x5B: true, 0x5C: true, 0x5D: true, // LWin RWin Apps
	0x6F: true, 0x90: true, // Numpad Divide, NumLock
	0xA3: true, 0xA5: true, // RControl RMenu
}

func (d *winDesktop) Key(vk uint16, ext, down bool) {
	scan, _, _ := pMapVirtualKeyW.Call(uintptr(vk), 0) // MAPVK_VK_TO_VSC
	var f uint32
	if ext || extendedVK[vk] {
		f |= kExtended
	}
	if !down {
		f |= kKeyUp
	}
	sendKey(keybdInput{vk: vk, scan: uint16(scan), flags: f})
}

func (d *winDesktop) Text(s string) {
	for _, u := range utf16.Encode([]rune(s)) {
		sendKey(keybdInput{scan: u, flags: kUnicode})
		sendKey(keybdInput{scan: u, flags: kUnicode | kKeyUp})
	}
}

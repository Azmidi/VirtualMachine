//go:build windows

package platform

import (
	"errors"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Privacy blackout works with a single full-virtual-screen window that is:
//   - topmost, so it covers everything the local person would see;
//   - layered + click-through (WS_EX_TRANSPARENT), so the remote viewer's
//     synthesized mouse and keyboard input passes straight through to the real
//     apps underneath;
//   - excluded from capture (WDA_EXCLUDEFROMCAPTURE), so our screen grab sees
//     the real desktop behind it while the physical monitor shows only black.
//
// WDA_EXCLUDEFROMCAPTURE needs Windows 10 version 2004 (build 19041) or newer.
// If it isn't honored, the capture would go black too, so SetPrivacy refuses to
// turn on rather than blanking what the viewer is watching.
var (
	pRegisterClassExW           = user32.NewProc("RegisterClassExW")
	pCreateWindowExW            = user32.NewProc("CreateWindowExW")
	pDefWindowProcW             = user32.NewProc("DefWindowProcW")
	pShowWindow                 = user32.NewProc("ShowWindow")
	pGetMessageW                = user32.NewProc("GetMessageW")
	pTranslateMessage           = user32.NewProc("TranslateMessage")
	pDispatchMessageW           = user32.NewProc("DispatchMessageW")
	pPostMessageW               = user32.NewProc("PostMessageW")
	pSetWindowPos               = user32.NewProc("SetWindowPos")
	pSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	pSetWindowDisplayAffinity   = user32.NewProc("SetWindowDisplayAffinity")
	pGetModuleHandleW           = kernel32.NewProc("GetModuleHandleW")
	pCreateSolidBrush           = gdi32.NewProc("CreateSolidBrush")
)

const (
	smXVirtual  = 76
	smYVirtual  = 77
	smCXVirtual = 78
	smCYVirtual = 79

	wsPopup         = 0x80000000
	wsExLayered     = 0x00080000
	wsExTransparent = 0x00000020
	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	wsExNoActivate  = 0x08000000

	swHide   = 0
	swShowNA = 8
	lwaAlpha = 0x02

	wdaExcludeFromCapture = 0x11

	swpNoActivate = 0x0010
	swpShowWindow = 0x0040

	wmAppShow = 0x8001 // WM_APP+1
	wmAppHide = 0x8002 // WM_APP+2
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type privacy struct {
	once      sync.Once
	ready     chan struct{}
	hwnd      uintptr
	supported bool
}

func privacyWndProc(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(msg), w, l)
	return r
}

func (p *privacy) start() {
	p.once.Do(func() {
		p.ready = make(chan struct{})
		go p.run()
	})
	<-p.ready
}

func (p *privacy) run() {
	// All window calls must stay on the thread that created the window.
	runtime.LockOSThread()

	className, _ := windows.UTF16PtrFromString("MiragePrivacyBlackout")
	hInst, _, _ := pGetModuleHandleW.Call(0)
	black, _, _ := pCreateSolidBrush.Call(0x000000)

	wc := wndClassExW{
		lpfnWndProc:   syscall.NewCallback(privacyWndProc),
		hInstance:     hInst,
		hbrBackground: black,
		lpszClassName: className,
	}
	wc.cbSize = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	ex := uintptr(wsExLayered | wsExTransparent | wsExTopmost | wsExToolWindow | wsExNoActivate)
	hwnd, _, _ := pCreateWindowExW.Call(ex, uintptr(unsafe.Pointer(className)), 0,
		uintptr(uint32(wsPopup)), 0, 0, 0, 0, 0, 0, hInst, 0)
	p.hwnd = hwnd

	if hwnd != 0 {
		pSetLayeredWindowAttributes.Call(hwnd, 0, 255, lwaAlpha)
		r, _, _ := pSetWindowDisplayAffinity.Call(hwnd, wdaExcludeFromCapture)
		p.supported = r != 0
	}
	close(p.ready)
	if hwnd == 0 {
		return
	}

	var m winMsg
	for {
		ret, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		switch m.message {
		case wmAppShow:
			coverVirtualScreen(hwnd)
			pShowWindow.Call(hwnd, swShowNA)
		case wmAppHide:
			pShowWindow.Call(hwnd, swHide)
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func metric(i uintptr) int32 {
	v, _, _ := pGetSystemMetrics.Call(i)
	return int32(v)
}

// coverVirtualScreen resizes the window to span every monitor, recomputed each
// time in case the display layout changed.
func coverVirtualScreen(hwnd uintptr) {
	x, y := metric(smXVirtual), metric(smYVirtual)
	w, h := metric(smCXVirtual), metric(smCYVirtual)
	pSetWindowPos.Call(hwnd, ^uintptr(0) /*HWND_TOPMOST*/, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate|swpShowWindow)
}

func (d *winDesktop) SetPrivacy(on bool) error {
	d.priv.start()
	if d.priv.hwnd == 0 {
		return errors.New("could not create the privacy window")
	}
	if on && !d.priv.supported {
		return errors.New("privacy mode needs Windows 10 version 2004 or newer")
	}
	msg := uintptr(wmAppHide)
	if on {
		msg = wmAppShow
	}
	pPostMessageW.Call(d.priv.hwnd, msg, 0, 0)
	return nil
}

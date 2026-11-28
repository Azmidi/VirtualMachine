//go:build windows

package platform

import (
	"errors"
	"image"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Webcam capture via Media Foundation. All COM work happens on one dedicated,
// COM-initialized thread; SetCamera/CaptureCamera marshal to it. The physical
// camera light turns on while the reader is open, which is the intended
// transparency signal to anyone at the laptop.
//
// This is a best-effort implementation that can't be exercised on the build
// machine (no camera, not Windows), so it is written to fail with an error
// rather than crash, and never to disturb screen sharing.
var (
	mfplat      = windows.NewLazySystemDLL("mfplat.dll")
	mf          = windows.NewLazySystemDLL("mf.dll")
	mfreadwrite = windows.NewLazySystemDLL("mfreadwrite.dll")
	ole32       = windows.NewLazySystemDLL("ole32.dll")

	pCoInitializeEx                    = ole32.NewProc("CoInitializeEx")
	pMFStartup                         = mfplat.NewProc("MFStartup")
	pMFCreateAttributes                = mfplat.NewProc("MFCreateAttributes")
	pMFCreateMediaType                 = mfplat.NewProc("MFCreateMediaType")
	pMFEnumDeviceSources               = mf.NewProc("MFEnumDeviceSources")
	pMFCreateSourceReaderFromMediaSrc  = mfreadwrite.NewProc("MFCreateSourceReaderFromMediaSource")
)

type guid struct {
	d1 uint32
	d2 uint16
	d3 uint16
	d4 [8]byte
}

func mkguid(d1 uint32, d2, d3 uint16, b ...byte) guid {
	var g guid
	g.d1, g.d2, g.d3 = d1, d2, d3
	copy(g.d4[:], b)
	return g
}

func (g *guid) ptr() uintptr { return uintptr(unsafe.Pointer(g)) }

var (
	iidMFMediaSource       = mkguid(0x279a808d, 0xaec7, 0x40c8, 0x9c, 0x6b, 0xa6, 0xb4, 0x92, 0xc7, 0x8a, 0x66)
	mfMediaTypeVideo       = mkguid(0x73646976, 0x0000, 0x0010, 0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71)
	mfVideoFormatRGB32     = mkguid(0x00000016, 0x0000, 0x0010, 0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71)
	mfMTMajorType          = mkguid(0x48eba18e, 0xf8c9, 0x4687, 0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f)
	mfMTSubtype            = mkguid(0xf7e34c9a, 0x42e8, 0x4714, 0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5)
	mfMTFrameSize          = mkguid(0x1652c33d, 0xd6b2, 0x4012, 0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d)
	mfReaderEnableVideoProc = mkguid(0xfb394f3d, 0xccf1, 0x42ee, 0xbb, 0xb3, 0xf9, 0xb8, 0x45, 0xd5, 0x68, 0x1d)
	mfDevsourceAttrType    = mkguid(0xc60ac5fe, 0x252a, 0x478f, 0xa0, 0xef, 0xbc, 0x8f, 0xa5, 0xf7, 0xca, 0xd3)
	mfDevsourceVidcap      = mkguid(0x8ac3587a, 0x4ae7, 0x42d8, 0x99, 0xe0, 0x0a, 0x60, 0x13, 0xee, 0xf9, 0x0f)
)

const (
	coinitMultithreaded = 0x0
	mfVersion           = 0x00020070
	mfFirstVideoStream  = 0xFFFFFFFC
	srStreamTick        = 0x100 // MF_SOURCE_READERF_STREAMTICK
	srEndOfStream       = 0x02  // MF_SOURCE_READERF_ENDOFSTREAM
	// cameraFlipV flips the image top-to-bottom. Media Foundation RGB32 frames
	// are commonly bottom-up; flip here if the picture comes out upside down.
	cameraFlipV = true
)

func comVtbl(obj uintptr) *[64]uintptr {
	return (*[64]uintptr)(unsafe.Pointer(*(*uintptr)(unsafe.Pointer(obj))))
}

// comCall invokes vtable method idx on obj; returns the HRESULT.
func comCall(obj uintptr, idx int, a ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(comVtbl(obj)[idx], append([]uintptr{obj}, a...)...)
	return r
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

type camReq struct {
	on    bool
	reply chan error
}

type camera struct {
	start sync.Once
	ctrl  chan camReq

	mu    sync.Mutex
	frame *image.RGBA
	fatal error
}

func (c *camera) ensure() error {
	c.start.Do(func() {
		c.ctrl = make(chan camReq)
		go c.loop()
	})
	if c.ctrl == nil {
		return errors.New("camera subsystem unavailable")
	}
	return nil
}

func (d *winDesktop) SetCamera(on bool) error {
	if err := d.cam.ensure(); err != nil {
		return err
	}
	reply := make(chan error, 1)
	d.cam.ctrl <- camReq{on: on, reply: reply}
	return <-reply
}

func (d *winDesktop) CaptureCamera() (*image.RGBA, error) {
	d.cam.mu.Lock()
	defer d.cam.mu.Unlock()
	if d.cam.fatal != nil {
		return nil, d.cam.fatal
	}
	if d.cam.frame == nil {
		return nil, errors.New("waiting for the first camera frame")
	}
	return d.cam.frame, nil
}

func (c *camera) loop() {
	runtime.LockOSThread()
	pCoInitializeEx.Call(0, coinitMultithreaded)
	if r, _, _ := pMFStartup.Call(mfVersion, 0); r != 0 {
		// Media Foundation unavailable; answer every request with an error.
		for req := range c.ctrl {
			req.reply <- errors.New("Media Foundation is not available on this system")
		}
		return
	}

	var reader uintptr
	var source uintptr
	var w, h int

	stop := func() {
		comRelease(reader)
		comRelease(source)
		reader, source, w, h = 0, 0, 0, 0
		c.mu.Lock()
		c.frame = nil
		c.mu.Unlock()
	}

	for {
		if reader == 0 {
			req, ok := <-c.ctrl
			if !ok {
				return
			}
			if !req.on {
				req.reply <- nil
				continue
			}
			var err error
			reader, source, w, h, err = openReader()
			if err != nil {
				stop()
			}
			req.reply <- err
			continue
		}

		// Running: service a pending request without blocking, then read a frame.
		select {
		case req, ok := <-c.ctrl:
			if !ok {
				stop()
				return
			}
			if req.on {
				req.reply <- nil // already running
			} else {
				stop()
				req.reply <- nil
			}
			continue
		default:
		}

		img, err := readFrame(reader, w, h)
		if err != nil {
			c.mu.Lock()
			c.frame = nil
			c.mu.Unlock()
			continue
		}
		if img != nil {
			c.mu.Lock()
			c.frame = img
			c.mu.Unlock()
		}
	}
}

func openReader() (reader, source uintptr, w, h int, err error) {
	var attrs uintptr
	if r, _, _ := pMFCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 1); r != 0 {
		return 0, 0, 0, 0, errors.New("MFCreateAttributes failed")
	}
	defer comRelease(attrs)
	comCall(attrs, 24 /*SetGUID*/, mfDevsourceAttrType.ptr(), mfDevsourceVidcap.ptr())

	var devices uintptr
	var count uint32
	if r, _, _ := pMFEnumDeviceSources.Call(attrs, uintptr(unsafe.Pointer(&devices)), uintptr(unsafe.Pointer(&count))); r != 0 {
		return 0, 0, 0, 0, errors.New("could not enumerate cameras")
	}
	if count == 0 || devices == 0 {
		return 0, 0, 0, 0, errors.New("no camera found on this laptop")
	}
	list := unsafe.Slice((*uintptr)(unsafe.Pointer(devices)), count)
	activate := list[0]
	for i := uint32(1); i < count; i++ {
		comRelease(list[i]) // use the first camera, free the rest
	}
	defer comRelease(activate)
	defer windows.CoTaskMemFree(unsafe.Pointer(devices))

	if r := comCall(activate, 33 /*ActivateObject*/, iidMFMediaSource.ptr(), uintptr(unsafe.Pointer(&source))); r != 0 {
		return 0, 0, 0, 0, errors.New("could not open the camera (is another app using it?)")
	}

	var ra uintptr
	pMFCreateAttributes.Call(uintptr(unsafe.Pointer(&ra)), 1)
	comCall(ra, 21 /*SetUINT32*/, mfReaderEnableVideoProc.ptr(), 1) // let MF convert to RGB32
	defer comRelease(ra)

	if r, _, _ := pMFCreateSourceReaderFromMediaSrc.Call(source, ra, uintptr(unsafe.Pointer(&reader))); r != 0 {
		comRelease(source)
		return 0, 0, 0, 0, errors.New("could not start the camera reader")
	}

	var mt uintptr
	pMFCreateMediaType.Call(uintptr(unsafe.Pointer(&mt)))
	comCall(mt, 24 /*SetGUID*/, mfMTMajorType.ptr(), mfMediaTypeVideo.ptr())
	comCall(mt, 24 /*SetGUID*/, mfMTSubtype.ptr(), mfVideoFormatRGB32.ptr())
	hr := comCall(reader, 7 /*SetCurrentMediaType*/, mfFirstVideoStream, 0, mt)
	comRelease(mt)
	if hr != 0 {
		comRelease(reader)
		comRelease(source)
		return 0, 0, 0, 0, errors.New("camera does not support a usable video format")
	}

	var cur uintptr
	if comCall(reader, 6 /*GetCurrentMediaType*/, mfFirstVideoStream, uintptr(unsafe.Pointer(&cur))) == 0 {
		var packed uint64
		comCall(cur, 8 /*GetUINT64*/, mfMTFrameSize.ptr(), uintptr(unsafe.Pointer(&packed)))
		w = int(packed >> 32)
		h = int(packed & 0xffffffff)
		comRelease(cur)
	}
	if w <= 0 || h <= 0 || w > 8000 || h > 8000 {
		comRelease(reader)
		comRelease(source)
		return 0, 0, 0, 0, errors.New("camera reported an invalid frame size")
	}
	return reader, source, w, h, nil
}

// readFrame reads one sample. It may return (nil, nil) when the reader produced
// only a stream tick and no picture yet.
func readFrame(reader uintptr, w, h int) (*image.RGBA, error) {
	var actualIdx, streamFlags uint32
	var ts int64
	var sample uintptr
	hr := comCall(reader, 9, /*ReadSample*/
		mfFirstVideoStream, 0,
		uintptr(unsafe.Pointer(&actualIdx)),
		uintptr(unsafe.Pointer(&streamFlags)),
		uintptr(unsafe.Pointer(&ts)),
		uintptr(unsafe.Pointer(&sample)))
	if hr != 0 {
		return nil, errors.New("camera read failed")
	}
	if streamFlags&srEndOfStream != 0 {
		return nil, errors.New("camera stream ended")
	}
	if sample == 0 {
		return nil, nil // stream tick, no frame
	}
	defer comRelease(sample)

	var buf uintptr
	if comCall(sample, 41 /*ConvertToContiguousBuffer*/, uintptr(unsafe.Pointer(&buf))) != 0 || buf == 0 {
		return nil, nil
	}
	defer comRelease(buf)

	var data uintptr
	var maxLen, curLen uint32
	if comCall(buf, 3, /*Lock*/
		uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&maxLen)),
		uintptr(unsafe.Pointer(&curLen))) != 0 || data == 0 {
		return nil, nil
	}
	defer comCall(buf, 4 /*Unlock*/)

	need := w * h * 4
	if int(curLen) < need {
		return nil, nil
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(data)), need)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rowBytes := w * 4
	for y := 0; y < h; y++ {
		sy := y
		if cameraFlipV {
			sy = h - 1 - y
		}
		s := src[sy*rowBytes : sy*rowBytes+rowBytes]
		d := img.Pix[y*rowBytes : y*rowBytes+rowBytes]
		for i := 0; i < rowBytes; i += 4 { // BGRX -> RGBA
			d[i], d[i+1], d[i+2], d[i+3] = s[i+2], s[i+1], s[i], 255
		}
	}
	return img, nil
}

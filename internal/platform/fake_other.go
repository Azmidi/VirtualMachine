//go:build !windows

// Non-Windows stand-ins so the agent can be built and tested on Linux/macOS.
// The fake desktop draws a moving test pattern and records input events.
package platform

import (
	"fmt"
	"image"
	"image/color"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type FakeDesktop struct {
	mu     sync.Mutex
	Events   []string
	start    time.Time
	cameraOn bool
}

func New() (Desktop, error) { return &FakeDesktop{start: time.Now()}, nil }

func (f *FakeDesktop) Capture() (*image.RGBA, error) {
	const w, h = 640, 360
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	off := int(time.Since(f.start).Milliseconds() / 50)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x + off), uint8(y), 128, 255})
		}
	}
	return img, nil
}

func (f *FakeDesktop) log(s string, a ...any) {
	f.mu.Lock()
	f.Events = append(f.Events, fmt.Sprintf(s, a...))
	log.Printf("fake input: %s", f.Events[len(f.Events)-1])
	f.mu.Unlock()
}

func (f *FakeDesktop) Snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Events...)
}

func (f *FakeDesktop) MouseMove(nx, ny float64)       { f.log("move %.2f %.2f", nx, ny) }
func (f *FakeDesktop) MouseButton(btn int, down bool) { f.log("button %d %v", btn, down) }
func (f *FakeDesktop) Wheel(dx, dy int)               { f.log("wheel %d %d", dx, dy) }
func (f *FakeDesktop) Key(vk uint16, ext, down bool)  { f.log("key %d %v", vk, down) }
func (f *FakeDesktop) Text(s string)                  { f.log("text %q", s) }
func (f *FakeDesktop) SetPrivacy(on bool) error { f.log("privacy %v", on); return nil }

func (f *FakeDesktop) SetCamera(on bool) error {
	f.log("camera %v", on)
	f.mu.Lock()
	f.cameraOn = on
	f.mu.Unlock()
	return nil
}

func (f *FakeDesktop) CaptureCamera() (*image.RGBA, error) {
	f.mu.Lock()
	on := f.cameraOn
	f.mu.Unlock()
	if !on {
		return nil, fmt.Errorf("camera is off")
	}
	// A distinct test pattern (mostly red) so it's clearly not the screen feed.
	const w, h = 480, 360
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	off := int(time.Since(f.start).Milliseconds() / 40)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{200, uint8((x + off) % 120), uint8(y % 120), 255})
		}
	}
	return img, nil
}

func ConfigDir() string {
	if d := os.Getenv("MIRROR_CONFIG_DIR"); d != "" {
		return d
	}
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "mirror")
}
func InstallDir() string                 { return ConfigDir() }
func InstalledExe() string               { exe, _ := os.Executable(); return exe }
func Protect(b []byte) ([]byte, error)   { return append([]byte(nil), b...), nil }
func Unprotect(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
func InstallStartup(string) error        { return nil }
func RemoveStartup() error               { return nil }
func StartDetached(string) error         { return nil }
func StopRunning()                       {}
func SingleInstance() bool               { return true }
func KeepAwake(bool)                     {}
func Message(title, text string, isError bool) {
	fmt.Fprintf(os.Stderr, "== %s ==\n%s\n", title, text)
}

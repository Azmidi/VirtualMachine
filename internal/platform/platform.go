// Package platform hides the OS-specific parts of the agent: screen capture,
// input injection, secret storage and start-at-login.
package platform

import "image"

// Desktop is the screen + input of the logged-in user's session.
type Desktop interface {
	// Capture returns the current primary-screen image (including cursor).
	Capture() (*image.RGBA, error)
	// MouseMove moves the cursor; nx, ny are 0..1 across the primary screen.
	MouseMove(nx, ny float64)
	// MouseButton presses or releases a button: 0 left, 1 middle, 2 right.
	MouseButton(btn int, down bool)
	// Wheel scrolls; units of 120 = one notch.
	Wheel(dx, dy int)
	// Key presses or releases a Windows virtual-key code.
	Key(vk uint16, ext, down bool)
	// Text types a Unicode string.
	Text(s string)
	// SetPrivacy turns the local blackout screen on or off. When on, the
	// laptop's physical display shows solid black while the remote viewer keeps
	// seeing and controlling the real desktop. Returns an error if the OS can't
	// do it (so the caller must not black out a screen the viewer would share).
	SetPrivacy(on bool) error
	// SetCamera starts or stops the webcam. The laptop's camera light turns on
	// while it is running. Returns an error if there is no camera or it can't be
	// opened. Turning it off releases the camera.
	SetCamera(on bool) error
	// CaptureCamera returns the latest webcam frame. Only valid after a
	// successful SetCamera(true).
	CaptureCamera() (*image.RGBA, error)
}

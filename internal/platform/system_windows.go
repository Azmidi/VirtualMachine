//go:build windows

package platform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	pSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")
	pMessageBoxW             = user32.NewProc("MessageBoxW")
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "MirrorAgent"

// ConfigDir is %APPDATA%\Mirror (per-user, roams with the profile).
func ConfigDir() string {
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "Mirror")
}

// InstallDir is %LOCALAPPDATA%\Mirror, where the agent copies itself.
func InstallDir() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Mirror")
}

const exeName = "mirror-agent.exe"

func InstalledExe() string { return filepath.Join(InstallDir(), exeName) }

// Protect encrypts b with Windows DPAPI so only this Windows user can read it.
func Protect(b []byte) ([]byte, error) {
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, 1 /*UI_FORBIDDEN*/, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func Unprotect(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("empty secret")
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, 1, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

// InstallStartup registers exe to run at every login of this user.
func InstallStartup(exe string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(runValue, `"`+exe+`" run`)
}

func RemoveStartup() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	err = k.DeleteValue(runValue)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

// StartDetached launches the agent in the background.
func StartDetached(exe string) error {
	cmd := exec.Command(exe, "run")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 /*DETACHED_PROCESS*/ | 0x00000200 /*NEW_PROCESS_GROUP*/}
	return cmd.Start()
}

// StopRunning kills other running agent processes.
func StopRunning() {
	self := os.Getpid()
	exec.Command("taskkill", "/F", "/IM", exeName, "/FI", "PID ne "+itoa(self)).Run()
}

func itoa(n int) string {
	var b [20]byte
	i := len(b)
	for {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
		if n == 0 {
			return string(b[i:])
		}
	}
}

var instanceMutex windows.Handle

// SingleInstance returns false if another agent is already running for this user.
func SingleInstance() bool {
	name, _ := windows.UTF16PtrFromString(`Local\MirrorAgentSingleton`)
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		windows.CloseHandle(h)
		return false
	}
	instanceMutex = h
	return err == nil
}

// KeepAwake stops Windows from going to sleep on idle while the agent runs.
// (Closing the lid still follows your power settings.)
func KeepAwake(on bool) {
	const esContinuous, esSystemRequired = 0x80000000, 0x00000001
	f := uintptr(esContinuous)
	if on {
		f |= esSystemRequired
	}
	pSetThreadExecutionState.Call(f)
}

// Message shows a dialog. Text in a Windows message box can be copied with Ctrl+C.
func Message(title, text string, isError bool) {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(text)
	flags := uintptr(0x40 | 0x10000) // MB_ICONINFORMATION | MB_SETFOREGROUND
	if isError {
		flags = 0x10 | 0x10000
	}
	pMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags)
}

# Mirage: your own remote access to your Windows laptop

See and control your laptop's screen from your phone or any other computer, from any network, without opening ports on your router.

```
 Phone / other PC (browser)  ──HTTPS──▶  Relay server (cloud)  ◀──HTTPS──  Windows laptop (mirage-agent.exe)
                └──────────── end-to-end encrypted (AES-256-GCM) ────────────┘
```

* **mirage-agent.exe** runs on the laptop. It starts at login, runs in the background with no window, and keeps an *outgoing* connection to the relay, which is why it works behind any Wi-Fi or NAT.
* **The relay** is a small server you host. It serves the viewer web page and passes encrypted bytes between the laptop and your browser. **It cannot see your screen or your password.**
* **The viewer** is a web page: open your relay's URL on any device, enter the Laptop ID and password.

## Setup (about 15 minutes, done once)

### 1. Host the relay

You need it on the internet with HTTPS. Pick one:

**Option A: Render (easiest, no domain needed).**
1. Put this folder in a GitHub repository (private is fine).
2. On render.com: **New → Blueprint**, pick the repo. It reads `render.yaml`, builds the `Dockerfile`, and generates a random `RELAY_TOKEN`.
3. When it's live, note the URL (like `https://mirage-relay-xxxx.onrender.com`) and copy `RELAY_TOKEN` from the service's **Environment** tab.

   `render.yaml` uses the always-on Starter plan (about $7/month). The free plan can go to sleep, and then the laptop looks offline until the relay is woken up.

**Option B: Any Linux VPS with a domain name.**
Point a domain (e.g. `mirage.example.com`) at the server, then:
```sh
go build -o relay ./cmd/relay           # or build on your PC with GOOS=linux
RELAY_TOKEN="$(openssl rand -hex 24)" ./relay -domain mirage.example.com
```
It gets its own Let's Encrypt certificate (ports 80 and 443 must be open on the *server*, not your home router). Run it under systemd so it restarts automatically.

Any other host that runs Docker containers and supports WebSockets works too (Fly.io, Railway, Koyeb, a Raspberry Pi behind Cloudflare Tunnel…).

### 2. Install the agent on the laptop

1. Copy the `windows` folder to the laptop.
2. Right-click `install.ps1` → **Run with PowerShell**.
3. Paste the relay URL and the relay token.
4. A window shows your **Laptop ID** and **password**. **Save them in your password manager now.** The password is not stored anywhere and can't be shown again (Ctrl+C copies the window's text).

The agent copies itself to `%LOCALAPPDATA%\Mirage`, starts now, and starts again at every login.

Windows SmartScreen may warn that the app is from an unknown publisher, because it isn't code-signed. Choose **More info → Run anyway**.

### 3. Connect

Open the relay URL on your phone or another computer, enter the Laptop ID and password, then tap **Connect**. Tick **Remember on this device** if it's your own device.

| On a computer | On a phone |
|---|---|
| Mouse and keyboard work as normal (click the screen first) | Tap = click, long-press = right-click |
| Scroll wheel scrolls | One-finger drag = click-and-drag |
| Toolbar has Win, Esc, Tab, Alt+Tab and Task Manager | Two-finger drag = scroll, ⌨ opens the keyboard |

The **Camera** button switches the view between the laptop's screen and its webcam. The **Blackout** button blanks the laptop's own screen to solid black while you keep seeing and controlling it. See "Camera view" and "Blackout mode" below.

Use **Low data** on mobile data. Turn your phone sideways for a bigger picture.

## Everyday commands (on the laptop)

Run these from a terminal in `%LOCALAPPDATA%\Mirage`:

* `mirage-agent.exe new-password`: makes a new password, and the old one stops working immediately
* `mirage-agent.exe uninstall`: removes startup entry, config and the app
* Log file: `%APPDATA%\Mirage\agent.log`

## Camera view

The **Camera** button in the viewer toolbar switches the stream from the laptop's screen to its **webcam**, and back. While the camera is on, the laptop's camera light turns on (it's hardware-controlled, so it's a reliable signal that the camera is in use). The camera is released when you switch back to the screen or disconnect.

Notes and caveats:
* Needs a working webcam with current Windows drivers. If there's no camera, or another app is already using it, the viewer shows "Camera unavailable" and stays on the screen view.
* It uses Windows Media Foundation to capture frames and converts them to RGB. If the picture comes out upside down on your hardware, flip the `cameraFlipV` constant in `internal/platform/camera_windows.go` (it's a one-line change) and rebuild.
* Mouse and keyboard still control the desktop while the camera view is up; the camera is a video source only.
* This is the newest feature and the hardest to test without the exact hardware, so if a particular laptop's camera misbehaves, send me the message from `%APPDATA%\Mirage\agent.log` and it's usually a quick fix.

## Blackout mode (privacy screen)

The **Blackout** button in the viewer toolbar makes the laptop's physical screen show solid black, with no text or indicator of any kind, while you keep seeing and controlling the real desktop remotely. Tap it again to restore the screen. It also turns off automatically when you disconnect, so the laptop never stays black.

How it works: the agent puts a full-screen black window on top of everything that is marked *exclude-from-capture*, so it is invisible to the screen grab (you still see the real desktop) and click-through (your remote mouse and keyboard pass straight to the apps underneath). Anyone physically at the laptop sees only black and their own input lands on the black window.

Requirements and caveats:
* Needs **Windows 10 version 2004 (2020) or newer**. On older Windows the viewer shows "Blackout unavailable" and the screen is left visible rather than blacking out what you're watching.
* It covers the normal desktop only. The Windows lock screen, the sign-in screen and UAC admin prompts sit on a separate secure desktop that no ordinary app can cover, so black-out doesn't apply there (the same limitation as remote control itself).
* It hides the screen, not sound. It does not block the physical power button or stop someone unplugging the laptop.

## Security design

* **No open ports on the laptop.** The agent only makes outgoing HTTPS connections.
* **End-to-end encryption.** The password is turned into a key with PBKDF2-SHA256 (310,000 rounds). Each session derives fresh AES-256-GCM keys with HKDF from random nonces from both sides. Message counters block replay and reordering. The relay sees only ciphertext.
* **Strong generated passwords.** They have about 99 bits of randomness, so even someone who runs or breaks into the relay can't guess them offline.
* **Lockout.** After 5 wrong passwords in 10 minutes, the laptop refuses all viewers for 10 minutes. The relay also rate-limits connection attempts per IP.
* **Secrets at rest** (relay token and password-derived key) are encrypted with Windows DPAPI, so only your Windows account can read them.
* **Only agents holding `RELAY_TOKEN`** can register with the relay.
* **One viewer at a time.** A new login kicks the previous one.
* **Hardened viewer page.** It uses a strict Content-Security-Policy, refuses to work over plain `http://` (except localhost) and can't be framed by other sites.

**What you trust:** whoever controls the relay could change the viewer web page it serves, and a malicious page could capture the password as you type it. Host the relay on an account only you control.

## Known limitations (MVP)

* **No lock screen, sign-in screen or UAC prompts.** Windows doesn't let a normal app see or control these. Set the laptop not to lock while you're away, or accept that you can't unlock it remotely. Ctrl+Alt+Del can't be sent.
* **The laptop must be awake.** The agent prevents idle sleep, but closing the lid still follows your power settings. Set "When I close the lid" to **Do nothing** in Power Options if you want it reachable with the lid shut. Enabling Wake-on-LAN is out of scope.
* **Primary monitor only.** No audio, file transfer or clipboard sync yet.
* **Elevated windows.** Apps running as Administrator ignore clicks from the agent (Windows UIPI).
* **Performance.** Frames are JPEG at 8–15 fps. That's good for normal work but not for video or games.

## Developing

```sh
go test ./...                                  # end-to-end tests (relay + agent + viewer protocol)
GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui -s -w" -o dist/mirage-agent.exe ./cmd/agent
RELAY_TOKEN=local-test-token-abcdefghijklmnop go run ./cmd/relay   # then open http://localhost:8080
```
On Linux/macOS the agent builds with a fake test-pattern desktop, so you can try the whole flow locally. `test/` has a Node and a Playwright check that run the real viewer code against it.

Layout: `cmd/agent` (laptop app), `cmd/relay` (server + `web/` viewer), `internal/proto` (encryption), `internal/agent`, `internal/relay`, `internal/platform` (Windows screen capture, SendInput, DPAPI, startup).

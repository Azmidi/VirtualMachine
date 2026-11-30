// Command mirage-agent runs on the Windows laptop.
//
//	mirage-agent.exe setup -relay https://your-relay.example.com -token RELAY_TOKEN
//	mirage-agent.exe new-password
//	mirage-agent.exe uninstall
//	mirage-agent.exe run            (what starts automatically at login)
//
// It is built as a GUI program, so it never opens a console window; results
// are shown in message boxes and the log is in %APPDATA%\Mirage\agent.log.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"mirage/internal/agent"
	"mirage/internal/platform"
)

const title = "Mirage remote access"

// These are optionally baked into a "pre-filled" build with:
//
//	go build -ldflags "-X main.bakedRelay=https://… -X main.bakedToken=… \
//	    -X main.bakedID=… -X main.bakedPassword=…" ./cmd/agent
//
// When all four are set and the program is double-clicked on a machine that is
// not set up yet, it installs itself silently-to-the-user using these values,
// so the person running it only has to approve "Run anyway" once. The install
// is still visible: it registers a Startup entry and shows a confirmation box.
// The relay URL alone (no secrets) is also used as a convenient default.
var (
	bakedRelay    string
	bakedToken    string
	bakedID       string
	bakedPassword string
)

func main() {
	if len(os.Args) < 2 {
		switch {
		case configExists():
			os.Args = append(os.Args, "run")
		case bakedRelay != "" && bakedToken != "" && bakedID != "" && bakedPassword != "":
			if err := provision(); err != nil {
				platform.Message(title, "Could not set up Mirage:\n\n"+err.Error(), true)
				os.Exit(1)
			}
			return
		default:
			platform.Message(title, "Mirage is not set up yet.\n\nRun install.ps1, or from a terminal:\n  mirage-agent.exe setup -relay https://YOUR-RELAY -token YOUR_RELAY_TOKEN", true)
			return
		}
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = run()
	case "setup":
		err = setup(os.Args[2:])
	case "new-password":
		err = newPassword()
	case "uninstall":
		err = uninstall()
	default:
		err = fmt.Errorf("unknown command %q (use setup, run, new-password or uninstall)", os.Args[1])
	}
	if err != nil {
		if os.Args[1] == "run" {
			log.Printf("fatal: %v", err)
		} else {
			platform.Message(title, "Error: "+err.Error(), true)
		}
		os.Exit(1)
	}
}

func openLog() {
	os.MkdirAll(platform.ConfigDir(), 0o700)
	p := filepath.Join(platform.ConfigDir(), "agent.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 5<<20 {
		os.Rename(p, p+".old")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	if runtime.GOOS == "windows" {
		log.SetOutput(f)
	} else {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
	}
}

func run() error {
	if !platform.SingleInstance() {
		return nil // already running
	}
	openLog()
	cfg, err := agent.LoadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	d, err := platform.New()
	if err != nil {
		return err
	}
	a, err := cfg.Agent(d)
	if err != nil {
		return err
	}
	if cfg.KeepAwake {
		go func() { // execution state is per-thread, so pin one thread for it
			runtime.LockOSThread()
			platform.KeepAwake(true)
			select {}
		}()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	log.Printf("Mirage agent starting (id %s, relay %s)", cfg.AgentID, cfg.RelayURL)
	return a.Run(ctx)
}

// checkRelay makes one test connection so setup fails early on typos.
func checkRelay(relayURL, id, token string) error {
	u, err := agent.AgentURL(relayURL, id)
	if err != nil {
		return err
	}
	d := websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 15 * time.Second}
	ws, resp, err := d.Dial(u, http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return errors.New("the relay rejected the relay token; check RELAY_TOKEN on the relay")
		}
		return fmt.Errorf("could not reach the relay at %s: %v", relayURL, err)
	}
	ws.Close()
	return nil
}

func installSelf() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	dst := platform.InstalledExe()
	if strings.EqualFold(filepath.Clean(self), filepath.Clean(dst)) {
		return dst, nil
	}
	platform.StopRunning()
	time.Sleep(500 * time.Millisecond)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	in, err := os.ReadFile(self)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(dst, in, 0o700); err != nil {
		return "", fmt.Errorf("copy to %s: %w", dst, err)
	}
	return dst, nil
}

func configExists() bool {
	_, err := agent.LoadConfig()
	return err == nil
}

// provision installs Mirage from the values baked into this build (relay, token,
// ID and password), for the one-click pre-filled installer. It mirrors setup()
// but uses the predetermined ID and password instead of generating them.
func provision() error {
	cfg := &agent.Config{
		RelayURL:  strings.TrimRight(bakedRelay, "/"),
		AgentID:   bakedID,
		KeepAwake: true,
	}
	if err := checkRelay(cfg.RelayURL, cfg.AgentID, bakedToken); err != nil {
		return err
	}
	if err := cfg.SetSecrets(bakedToken, bakedPassword); err != nil {
		return err
	}
	exe, err := installSelf()
	if err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	if err := platform.InstallStartup(exe); err != nil {
		return fmt.Errorf("register at startup: %w", err)
	}
	if err := platform.StartDetached(exe); err != nil {
		return fmt.Errorf("start agent: %w", err)
	}
	platform.Message(title, "Mirage is installed and running in the background.\n\n"+
		"It will start automatically every time you log in. There is no window to keep open; "+
		"you can close this box.\n\n"+
		"To remove it later, open the Mirage folder in AppData\\Local and run: mirage-agent.exe uninstall", false)
	return nil
}

func setup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	relay := fs.String("relay", bakedRelay, "relay URL, e.g. https://mirage-relay.onrender.com")
	token := fs.String("token", "", "the relay's RELAY_TOKEN")
	keepAwake := fs.Bool("keep-awake", true, "stop the laptop sleeping on idle while the agent runs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *relay == "" || *token == "" {
		return errors.New("setup needs -relay and -token")
	}
	cfg := &agent.Config{RelayURL: strings.TrimRight(*relay, "/"), KeepAwake: *keepAwake}
	if old, err := agent.LoadConfig(); err == nil && old.AgentID != "" {
		cfg.AgentID = old.AgentID // keep the same ID on re-setup
	} else {
		cfg.AgentID = agent.NewAgentID()
	}
	if err := checkRelay(cfg.RelayURL, cfg.AgentID, *token); err != nil {
		return err
	}
	pw := agent.NewPassword()
	if err := cfg.SetSecrets(*token, pw); err != nil {
		return err
	}
	exe, err := installSelf()
	if err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	if err := platform.InstallStartup(exe); err != nil {
		return fmt.Errorf("register at startup: %w", err)
	}
	if err := platform.StartDetached(exe); err != nil {
		return fmt.Errorf("start agent: %w", err)
	}
	showCredentials(cfg, pw, "Mirage is installed and running. It will start automatically every time you log in.")
	return nil
}

func showCredentials(cfg *agent.Config, pw, intro string) {
	platform.Message(title, intro+"\n\n"+
		"Open on your phone or other computer:\n    "+cfg.RelayURL+"\n\n"+
		"Laptop ID:   "+cfg.AgentID+"\n"+
		"Password:    "+pw+"\n\n"+
		"Save the password in your password manager NOW. It is not stored anywhere and cannot be shown again "+
		"(you can make a new one with: mirage-agent.exe new-password).\n\n"+
		"Tip: press Ctrl+C to copy the text of this box.", false)
}

func newPassword() error {
	cfg, err := agent.LoadConfig()
	if err != nil {
		return errors.New("Mirage is not set up yet; run setup first")
	}
	pw := agent.NewPassword()
	if err := cfg.SetSecrets("", pw); err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	platform.StopRunning()
	time.Sleep(500 * time.Millisecond)
	platform.StartDetached(platform.InstalledExe())
	showCredentials(cfg, pw, "New password created. The old password no longer works.")
	return nil
}

func uninstall() error {
	platform.RemoveStartup()
	platform.StopRunning()
	time.Sleep(500 * time.Millisecond)
	os.RemoveAll(platform.ConfigDir())
	os.Remove(platform.InstalledExe())
	platform.Message(title, "Mirage has been removed from this laptop.", false)
	return nil
}

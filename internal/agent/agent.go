// Package agent is the laptop side: it keeps an outbound connection to the
// relay (so no ports need to be opened) and serves one encrypted viewer session
// at a time.
package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"image"
	"image/jpeg"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/image/draw"

	"mirage/internal/platform"
	"mirage/internal/proto"
)

type Agent struct {
	RelayURL string // https://relay.example.com
	ID       string
	Token    string
	Key      []byte // long-term key K derived from the password
	Salt     []byte
	Iter     int
	Desktop  platform.Desktop

	failMu   sync.Mutex
	failures []time.Time
}

// AgentURL converts the relay's https URL into the agent WebSocket URL.
// Plain http/ws is only allowed for localhost testing.
func AgentURL(relay, id string) (string, error) {
	u, err := url.Parse(strings.TrimRight(relay, "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid relay URL %q", relay)
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		h := u.Hostname()
		if h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return "", errors.New("relay URL must use https://")
		}
		u.Scheme = "ws"
	default:
		return "", errors.New("relay URL must start with https://")
	}
	u.Path += "/agent"
	u.RawQuery = url.Values{"id": {id}}.Encode()
	return u.String(), nil
}

// Run keeps the agent connected until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	wsURL, err := AgentURL(a.RelayURL, a.ID)
	if err != nil {
		return err
	}
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := a.connectOnce(ctx, wsURL)
		if ctx.Err() != nil {
			break
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		log.Printf("relay connection ended: %v (retrying in %s)", err, backoff)
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
	return ctx.Err()
}

type wsConn struct {
	ws *websocket.Conn
	mu sync.Mutex
}

func (c *wsConn) send(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return c.ws.WriteMessage(websocket.BinaryMessage, b)
}

func (a *Agent) connectOnce(ctx context.Context, wsURL string) error {
	d := websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 20 * time.Second, WriteBufferSize: 256 << 10}
	ws, resp, err := d.DialContext(ctx, wsURL, http.Header{"Authorization": {"Bearer " + a.Token}})
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return errors.New("relay rejected the relay token")
		}
		return err
	}
	defer ws.Close()
	ws.SetReadLimit(1 << 20)
	log.Printf("connected to relay as %s", a.ID)
	c := &wsConn{ws: ws}

	// Keepalive. Some proxies (e.g. Render) don't reliably forward the relay's
	// server-initiated pings, which made the link look dead after ~90s and
	// flap. So the agent drives its own pings (client->server is forwarded
	// reliably) and treats a pong, a relay ping, or any message as liveness.
	ws.SetReadDeadline(time.Now().Add(90 * time.Second))
	bump := func() { ws.SetReadDeadline(time.Now().Add(90 * time.Second)) }
	ws.SetPongHandler(func(string) error { bump(); return nil })
	ws.SetPingHandler(func(p string) error {
		bump()
		c.mu.Lock()
		defer c.mu.Unlock()
		return ws.WriteControl(websocket.PongMessage, []byte(p), time.Now().Add(10*time.Second))
	})
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()

	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-t.C:
				c.mu.Lock()
				err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
				c.mu.Unlock()
				if err != nil {
					ws.Close()
					return
				}
			}
		}
	}()

	var cancel context.CancelFunc = func() {}
	var inbox chan []byte
	defer func() { cancel() }()

	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			return err
		}
		ws.SetReadDeadline(time.Now().Add(90 * time.Second))
		if mt == websocket.TextMessage {
			var m struct{ Type string }
			json.Unmarshal(data, &m)
			switch m.Type {
			case "viewer_connected":
				cancel()
				sctx, cf := context.WithCancel(ctx)
				cancel = cf
				inbox = make(chan []byte, 512)
				go a.session(sctx, inbox, c.send)
			case "viewer_disconnected":
				cancel()
				inbox = nil
			}
			continue
		}
		if inbox != nil {
			select {
			case inbox <- data:
			case <-time.After(5 * time.Second):
				log.Printf("viewer session stalled; dropping it")
				cancel()
				inbox = nil
			}
		}
	}
}

// Lockout: 5 bad passwords within 10 minutes locks viewers out for 10 minutes.
func (a *Agent) locked() bool {
	a.failMu.Lock()
	defer a.failMu.Unlock()
	cut := time.Now().Add(-10 * time.Minute)
	keep := a.failures[:0]
	for _, t := range a.failures {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	a.failures = keep
	return len(keep) >= 5
}

func (a *Agent) fail() {
	a.failMu.Lock()
	a.failures = append(a.failures, time.Now())
	a.failMu.Unlock()
}

func plainError(code string) []byte { return append([]byte("MIRX"), code...) }

type session struct {
	a       *Agent
	ch      *proto.Channel
	sendRaw func([]byte) error
	sealMu  sync.Mutex

	cfgMu   sync.Mutex
	quality int
	maxW    int
	fps     int
	force   bool
	camera  bool

	credits chan struct{}
	keys    map[uint16]bool
	buttons map[int]bool
}

func (s *session) sendSealed(plain []byte) error {
	s.sealMu.Lock()
	defer s.sealMu.Unlock()
	return s.sendRaw(s.ch.Seal(plain))
}

func (s *session) sendJSON(v any) error {
	b, _ := json.Marshal(v)
	return s.sendSealed(append([]byte{proto.KindJSON}, b...))
}

func (a *Agent) session(ctx context.Context, inbox <-chan []byte, send func([]byte) error) {
	if a.locked() {
		log.Printf("viewer refused: too many wrong passwords recently")
		send(plainError("locked"))
		return
	}
	agentNonce := proto.Random(proto.NonceLen)
	if err := send(proto.AgentHello(a.Salt, a.Iter, agentNonce)); err != nil {
		return
	}
	var first []byte
	select {
	case first = <-inbox:
	case <-ctx.Done():
		return
	case <-time.After(60 * time.Second):
		return
	}
	vn, sealed, err := proto.ParseViewerHello(first)
	if err != nil {
		send(plainError("badhello"))
		return
	}
	ch, err := proto.NewChannel(a.Key, agentNonce, vn, true)
	if err != nil {
		return
	}
	p, err := ch.Open(sealed)
	if err != nil || len(p) < 1 || p[0] != proto.KindJSON || !bytes.Contains(p, []byte(`"auth"`)) {
		a.fail()
		log.Printf("viewer sent a wrong password")
		time.Sleep(2 * time.Second)
		send(plainError("auth"))
		return
	}
	log.Printf("viewer authenticated")

	s := &session{a: a, ch: ch, sendRaw: send, quality: 60, maxW: 1920, fps: 12, force: true,
		credits: make(chan struct{}, 2), keys: map[uint16]bool{}, buttons: map[int]bool{}}
	s.credits <- struct{}{}
	s.credits <- struct{}{}
	host, _ := os.Hostname()
	if err := s.sendJSON(map[string]any{"t": "ok", "host": host}); err != nil {
		return
	}
	defer s.releaseAll()
	s.a.Desktop.SetPrivacy(false) // start every session with the screen visible
	s.a.Desktop.SetCamera(false)  // and the camera off

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.stream(sctx)

	for {
		select {
		case <-ctx.Done():
			return
		case m := <-inbox:
			p, err := ch.Open(m)
			if err != nil {
				log.Printf("dropping session: %v", err)
				return
			}
			if len(p) < 1 || p[0] != proto.KindJSON {
				continue
			}
			if !s.handle(p[1:]) {
				return
			}
		}
	}
}

type inMsg struct {
	T   string  `json:"t"`
	X   float64 `json:"x"`
	Y   float64 `json:"y"`
	B   int     `json:"b"`
	D   bool    `json:"d"`
	DX  int     `json:"dx"`
	DY  int     `json:"dy"`
	VK  uint16  `json:"vk"`
	E   bool    `json:"e"`
	S   string  `json:"s"`
	Q   int     `json:"q"`
	MW  int     `json:"mw"`
	FPS int     `json:"fps"`
}

func clampInt(v, lo, hi int) int { return max(lo, min(hi, v)) }

func (s *session) handle(b []byte) bool {
	var m inMsg
	if json.Unmarshal(b, &m) != nil {
		return true
	}
	d := s.a.Desktop
	switch m.T {
	case "m":
		d.MouseMove(m.X, m.Y)
	case "b":
		if m.B >= 0 && m.B <= 2 {
			d.MouseButton(m.B, m.D)
			s.buttons[m.B] = m.D
		}
	case "w":
		d.Wheel(clampInt(m.DX, -1200, 1200), clampInt(m.DY, -1200, 1200))
	case "k":
		if m.VK > 0 && m.VK < 256 {
			d.Key(m.VK, m.E, m.D)
			s.keys[m.VK] = m.D
		}
	case "txt":
		if len(m.S) <= 4096 {
			d.Text(m.S)
		}
	case "ack":
		select {
		case s.credits <- struct{}{}:
		default:
		}
	case "cfg":
		s.cfgMu.Lock()
		if m.Q > 0 {
			s.quality = clampInt(m.Q, 10, 95)
		}
		if m.MW > 0 {
			s.maxW = clampInt(m.MW, 320, 3840)
		}
		if m.FPS > 0 {
			s.fps = clampInt(m.FPS, 1, 30)
		}
		s.force = true
		s.cfgMu.Unlock()
	case "priv":
		if err := d.SetPrivacy(m.D); err != nil {
			log.Printf("privacy mode: %v", err)
			s.sendJSON(map[string]any{"t": "priv", "on": false, "ok": false, "msg": err.Error()})
		} else {
			log.Printf("privacy mode %v", m.D)
			s.sendJSON(map[string]any{"t": "priv", "on": m.D, "ok": true})
		}
	case "cam":
		if err := d.SetCamera(m.D); err != nil {
			log.Printf("camera: %v", err)
			s.sendJSON(map[string]any{"t": "cam", "on": false, "ok": false, "msg": err.Error()})
		} else {
			s.cfgMu.Lock()
			s.camera = m.D
			s.force = true
			s.cfgMu.Unlock()
			log.Printf("camera %v", m.D)
			s.sendJSON(map[string]any{"t": "cam", "on": m.D, "ok": true})
		}
	case "bye":
		return false
	}
	return true
}

// releaseAll lifts any keys/buttons still held so nothing stays stuck.
func (s *session) releaseAll() {
	for vk, down := range s.keys {
		if down {
			s.a.Desktop.Key(vk, false, false)
		}
	}
	for b, down := range s.buttons {
		if down {
			s.a.Desktop.MouseButton(b, false)
		}
	}
	// Never leave the laptop blacked out or the camera running after the viewer
	// is gone.
	s.a.Desktop.SetPrivacy(false)
	s.a.Desktop.SetCamera(false)
	log.Printf("viewer session ended")
}

var seed = maphash.MakeSeed()

func (s *session) stream(ctx context.Context) {
	var lastHash uint64
	var lastErr string
	buf := new(bytes.Buffer)
	for ctx.Err() == nil {
		s.cfgMu.Lock()
		q, mw, fps, force, camera := s.quality, s.maxW, s.fps, s.force, s.camera
		s.force = false
		s.cfgMu.Unlock()
		next := time.Now().Add(time.Second / time.Duration(fps))

		// Wait for the viewer to have room for another frame (flow control).
		select {
		case <-s.credits:
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
			// An ack was probably lost; send anyway so the stream never stalls.
		}
		capture := s.a.Desktop.Capture
		if camera {
			capture = s.a.Desktop.CaptureCamera
		}
		img, err := capture()
		if err != nil {
			if err.Error() != lastErr {
				log.Printf("capture: %v", err)
				lastErr = err.Error()
				s.sendJSON(map[string]any{"t": "status", "msg": err.Error()})
			}
			s.giveBack()
			sleepUntil(ctx, time.Now().Add(time.Second))
			continue
		}
		lastErr = ""
		h := maphash.Bytes(seed, img.Pix)
		if h == lastHash && !force {
			s.giveBack() // nothing changed; keep the credit
			sleepUntil(ctx, next)
			continue
		}
		lastHash = h

		var out image.Image = img
		if w := img.Bounds().Dx(); w > mw {
			nh := img.Bounds().Dy() * mw / w
			dst := image.NewRGBA(image.Rect(0, 0, mw, nh))
			draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
			out = dst
		}
		buf.Reset()
		buf.WriteByte(proto.KindFrame)
		binary.Write(buf, binary.BigEndian, uint16(out.Bounds().Dx()))
		binary.Write(buf, binary.BigEndian, uint16(out.Bounds().Dy()))
		if err := jpeg.Encode(buf, out, &jpeg.Options{Quality: q}); err != nil {
			s.giveBack()
			continue
		}
		if err := s.sendSealed(buf.Bytes()); err != nil {
			return
		}
		sleepUntil(ctx, next)
	}
}

func (s *session) giveBack() {
	select {
	case s.credits <- struct{}{}:
	default:
	}
}

func sleepUntil(ctx context.Context, t time.Time) {
	d := time.Until(t)
	if d <= 0 {
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

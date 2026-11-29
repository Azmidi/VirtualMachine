// Package relay is a dumb, authenticated pipe between one agent and one viewer.
//
// The relay cannot read session content: everything after the handshake is
// end-to-end encrypted between agent and viewer (see package proto). The relay
// token only controls who may register as an agent.
package relay

import (
	"crypto/subtle"
	"encoding/json"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"mirage/internal/proto"
)

var idRe = regexp.MustCompile(`^[a-z0-9]{6,40}$`)

type Server struct {
	Token  string // shared secret agents must present
	Static fs.FS  // viewer web app

	mu     sync.Mutex
	agents map[string]*agentConn
	limit  map[string]*bucket
}

type conn struct {
	ws *websocket.Conn
	wm sync.Mutex
}

func (c *conn) write(mt int, data []byte) error {
	c.wm.Lock()
	defer c.wm.Unlock()
	c.ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return c.ws.WriteMessage(mt, data)
}

func (c *conn) close(code int, reason string) {
	c.wm.Lock()
	c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	c.wm.Unlock()
	c.ws.Close()
}

type agentConn struct {
	*conn
	mu     sync.Mutex
	viewer *conn
}

type bucket struct {
	tokens float64
	last   time.Time
}

func New(token string, static fs.FS) *Server {
	return &Server{Token: token, Static: static, agents: map[string]*agentConn{}, limit: map[string]*bucket{}}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/agent", s.handleAgent)
	mux.HandleFunc("/viewer", s.handleViewer)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	files := http.FileServer(http.FS(s.Static))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob: data:; connect-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
	return mux
}

func clientIP(r *http.Request) string {
	// Most PaaS hosts put the real client IP first in X-Forwarded-For.
	if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
		return strings.TrimSpace(strings.Split(xf, ",")[0])
	}
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

// allow is a per-IP token bucket. It's a coarse flood guard only; the real
// brute-force defense is the agent's 5-wrong-password lockout. Keep it generous
// so normal retries and agent reconnects (which share a NAT IP with the viewer)
// don't get blocked: burst 60, refill ~1/sec.
const rlBurst = 60

func (s *Server) allow(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	b := s.limit[ip]
	if b == nil {
		if len(s.limit) > 10000 {
			s.limit = map[string]*bucket{}
		}
		b = &bucket{tokens: rlBurst, last: now}
		s.limit[ip] = b
	}
	b.tokens = min(rlBurst, b.tokens+now.Sub(b.last).Seconds())
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  32 << 10,
	WriteBufferSize: 256 << 10,
	CheckOrigin: func(r *http.Request) bool {
		o := r.Header.Get("Origin")
		if o == "" {
			return true // non-browser client (the agent)
		}
		u, err := url.Parse(o)
		return err == nil && u.Host == r.Host
	},
}

func keepalive(c *conn, done chan struct{}) {
	c.ws.SetReadDeadline(time.Now().Add(75 * time.Second))
	c.ws.SetPongHandler(func(string) error {
		c.ws.SetReadDeadline(time.Now().Add(75 * time.Second))
		return nil
	})
	// Clients drive their own pings; treat an incoming ping as liveness and
	// answer it (in addition to gorilla's default pong).
	c.ws.SetPingHandler(func(m string) error {
		c.ws.SetReadDeadline(time.Now().Add(75 * time.Second))
		c.wm.Lock()
		defer c.wm.Unlock()
		err := c.ws.WriteControl(websocket.PongMessage, []byte(m), time.Now().Add(10*time.Second))
		if err == websocket.ErrCloseSent {
			return nil
		}
		return err
	})
	t := time.NewTicker(25 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			c.wm.Lock()
			err := c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
			c.wm.Unlock()
			if err != nil {
				c.ws.Close()
				return
			}
		}
	}
}

func control(typ string) []byte {
	b, _ := json.Marshal(map[string]string{"type": typ})
	return b
}

func (s *Server) handleAgent(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	id := r.URL.Query().Get("id")
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !s.allow(ip) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	if subtle.ConstantTimeCompare([]byte(tok), []byte(s.Token)) != 1 || s.Token == "" {
		log.Printf("agent auth rejected from %s", ip)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !idRe.MatchString(id) {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(proto.MaxMessage)
	a := &agentConn{conn: &conn{ws: ws}}

	s.mu.Lock()
	old := s.agents[id]
	s.agents[id] = a
	s.mu.Unlock()
	if old != nil {
		old.close(websocket.ClosePolicyViolation, "replaced by new agent connection")
	}
	log.Printf("agent %s online from %s", id, ip)

	done := make(chan struct{})
	go keepalive(a.conn, done)
	defer func() {
		close(done)
		s.mu.Lock()
		if s.agents[id] == a {
			delete(s.agents, id)
		}
		s.mu.Unlock()
		a.mu.Lock()
		v := a.viewer
		a.viewer = nil
		a.mu.Unlock()
		if v != nil {
			v.close(websocket.CloseGoingAway, "laptop went offline")
		}
		ws.Close()
		log.Printf("agent %s offline", id)
	}()

	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		ws.SetReadDeadline(time.Now().Add(75 * time.Second))
		if mt != websocket.BinaryMessage {
			continue
		}
		a.mu.Lock()
		v := a.viewer
		a.mu.Unlock()
		if v != nil {
			if err := v.write(websocket.BinaryMessage, data); err != nil {
				v.ws.Close()
			}
		}
	}
}

func (s *Server) handleViewer(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	id := r.URL.Query().Get("id")
	if !s.allow(ip) {
		http.Error(w, "too many attempts, wait a minute", http.StatusTooManyRequests)
		return
	}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)
	v := &conn{ws: ws}

	s.mu.Lock()
	a := s.agents[id]
	s.mu.Unlock()
	if a == nil || !idRe.MatchString(id) {
		// Send the reason as a normal data message first: some hosting proxies
		// (e.g. Render) drop the WebSocket close code/reason, so the browser
		// would otherwise only see a generic failure.
		v.write(websocket.BinaryMessage, []byte("MIRXoffline"))
		v.close(4404, "laptop is offline or the ID is wrong")
		return
	}

	// One viewer at a time; a new viewer replaces the old one.
	a.mu.Lock()
	old := a.viewer
	a.viewer = v
	a.mu.Unlock()
	if old != nil {
		old.write(websocket.BinaryMessage, []byte("MIRXreplaced"))
		old.close(4409, "another viewer connected")
	}
	if err := a.write(websocket.TextMessage, control("viewer_connected")); err != nil {
		v.close(websocket.CloseInternalServerErr, "laptop unreachable")
		return
	}
	log.Printf("viewer for %s connected from %s", id, ip)

	done := make(chan struct{})
	go keepalive(v, done)
	defer func() {
		close(done)
		a.mu.Lock()
		mine := a.viewer == v
		if mine {
			a.viewer = nil
		}
		a.mu.Unlock()
		if mine {
			a.write(websocket.TextMessage, control("viewer_disconnected"))
		}
		ws.Close()
		log.Printf("viewer for %s disconnected", id)
	}()

	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		ws.SetReadDeadline(time.Now().Add(75 * time.Second))
		if mt != websocket.BinaryMessage {
			continue
		}
		a.mu.Lock()
		cur := a.viewer
		a.mu.Unlock()
		if cur != v {
			return
		}
		if err := a.write(websocket.BinaryMessage, data); err != nil {
			return
		}
	}
}

//go:build !windows

package agent

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"

	"mirage/internal/platform"
	"mirage/internal/proto"
	"mirage/internal/relay"
)

const testToken = "test-relay-token-0123456789abcdef"

func startStack(t *testing.T, password string) (string, *platform.FakeDesktop, *Agent) {
	t.Helper()
	srv := httptest.NewServer(relay.New(testToken, fstest.MapFS{"index.html": {Data: []byte("hi")}}).Handler())
	t.Cleanup(srv.Close)
	d, _ := platform.New()
	salt := proto.Random(16)
	k, _ := proto.DeriveKey(password, salt, proto.MinIter)
	a := &Agent{RelayURL: srv.URL, ID: "testlaptop01", Token: testToken, Key: k, Salt: salt, Iter: proto.MinIter, Desktop: d}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go a.Run(ctx)
	time.Sleep(300 * time.Millisecond)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), d.(*platform.FakeDesktop), a
}

type viewer struct {
	ws *websocket.Conn
	ch *proto.Channel
}

func dialViewer(t *testing.T, base, password string) (*viewer, string) {
	t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial(base+"/viewer?id=testlaptop01", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, hello, err := ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	salt, iter, an, err := proto.ParseAgentHello(hello)
	if err != nil {
		t.Fatalf("hello: %v (%q)", err, hello)
	}
	k, _ := proto.DeriveKey(password, salt, iter)
	vn := proto.Random(32)
	ch, _ := proto.NewChannel(k, an, vn, false)
	ws.WriteMessage(websocket.BinaryMessage, proto.ViewerHello(vn, ch.Seal(append([]byte{0}, `{"t":"auth"}`...))))
	_, reply, err := ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(reply), "MIRX") {
		return nil, string(reply[4:])
	}
	p, err := ch.Open(reply)
	if err != nil || !strings.Contains(string(p), `"ok"`) {
		t.Fatalf("expected ok, got %v %q", err, p)
	}
	return &viewer{ws, ch}, ""
}

type privReply struct {
	On bool `json:"on"`
	OK bool `json:"ok"`
}

// readTagged reads sealed messages, acking frames, until a JSON reply of kind tag.
func readTagged(t *testing.T, v *viewer, tag string) privReply {
	t.Helper()
	v.ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		_, m, err := v.ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		p, err := v.ch.Open(m)
		if err != nil {
			t.Fatal(err)
		}
		if p[0] == proto.KindFrame {
			v.send(t, map[string]any{"t": "ack"})
			continue
		}
		var msg struct {
			T string `json:"t"`
			privReply
		}
		if err := json.Unmarshal(p[1:], &msg); err != nil {
			t.Fatal(err)
		}
		if msg.T == tag {
			return msg.privReply
		}
	}
}

func (v *viewer) send(t *testing.T, m any) {
	b, _ := json.Marshal(m)
	if err := v.ws.WriteMessage(websocket.BinaryMessage, v.ch.Seal(append([]byte{0}, b...))); err != nil {
		t.Fatal(err)
	}
}

func TestEndToEnd(t *testing.T) {
	base, desk, _ := startStack(t, "right-password")
	v, errCode := dialViewer(t, base, "right-password")
	if errCode != "" {
		t.Fatalf("auth failed: %s", errCode)
	}
	// Receive a few frames, acking each.
	for i := 0; i < 3; i++ {
		_, m, err := v.ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		p, err := v.ch.Open(m)
		if err != nil {
			t.Fatal(err)
		}
		if p[0] != proto.KindFrame || p[5] != 0xFF || p[6] != 0xD8 {
			t.Fatalf("frame %d is not a JPEG (kind %d)", i, p[0])
		}
		v.send(t, map[string]any{"t": "ack"})
	}
	v.send(t, map[string]any{"t": "m", "x": 0.5, "y": 0.25})
	v.send(t, map[string]any{"t": "b", "b": 0, "d": true})
	v.send(t, map[string]any{"t": "k", "vk": 65, "d": true})
	v.send(t, map[string]any{"t": "txt", "s": "héllo"})
	// Turn blackout on; expect an ack frame of type priv back.
	v.send(t, map[string]any{"t": "priv", "d": true})
	if got := readTagged(t, v, "priv"); !got.On || !got.OK {
		t.Fatalf("privacy on reply = %+v", got)
	}
	// Switch to the webcam; expect a cam ack and then a frame from the camera.
	v.send(t, map[string]any{"t": "cam", "d": true})
	if got := readTagged(t, v, "cam"); !got.On || !got.OK {
		t.Fatalf("camera on reply = %+v", got)
	}
	v.send(t, map[string]any{"t": "cam", "d": false})
	if got := readTagged(t, v, "cam"); got.On {
		t.Fatalf("camera off reply = %+v", got)
	}
	v.send(t, map[string]any{"t": "bye"})
	time.Sleep(300 * time.Millisecond)
	got := strings.Join(desk.Snapshot(), "|")
	if !strings.Contains(got, "camera true") || !strings.Contains(got, "camera false") {
		t.Errorf("camera was not toggled: %s", got)
	}
	if !strings.Contains(got, "privacy true") {
		t.Errorf("privacy was not turned on: %s", got)
	}
	// Ending the session must turn blackout and the camera back off (teardown
	// order is privacy then camera, so the snapshot ends that way).
	if !strings.HasSuffix(got, "privacy false|camera false") {
		t.Errorf("privacy/camera not reset at session end: %s", got)
	}
	for _, want := range []string{"move 0.50 0.25", "button 0 true", "key 65 true", `text "héllo"`, "button 0 false", "key 65 false"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in events %s", want, got)
		}
	}
	// Held keys/buttons are released when the session ends (the trailing events
	// are the privacy-off and camera-off from teardown).
	if !strings.Contains(got, "key 65 false") || !strings.Contains(got, "button 0 false") {
		t.Errorf("held input not released at end: %s", got)
	}
}

func TestWrongPasswordAndLockout(t *testing.T) {
	base, _, a := startStack(t, "right-password")
	for i := 0; i < 5; i++ {
		_, code := dialViewer(t, base, "wrong")
		if code != "auth" {
			t.Fatalf("attempt %d: want auth error, got %q", i, code)
		}
	}
	if !a.locked() {
		t.Fatal("agent should be locked after 5 failures")
	}
	ws, _, _ := websocket.DefaultDialer.Dial(base+"/viewer?id=testlaptop01", nil)
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, m, _ := ws.ReadMessage()
	if string(m) != "MIRXlocked" {
		t.Fatalf("want locked, got %q", m)
	}
}

func TestReplayRejected(t *testing.T) {
	base, desk, _ := startStack(t, "pw")
	v, _ := dialViewer(t, base, "pw")
	msg := v.ch.Seal(append([]byte{0}, `{"t":"txt","s":"once"}`...))
	v.ws.WriteMessage(websocket.BinaryMessage, msg)
	v.ws.WriteMessage(websocket.BinaryMessage, msg) // replay -> session dropped
	v.ws.WriteMessage(websocket.BinaryMessage, v.ch.Seal(append([]byte{0}, `{"t":"txt","s":"after"}`...)))
	time.Sleep(300 * time.Millisecond)
	got := strings.Join(desk.Snapshot(), "|")
	if strings.Count(got, "once") != 1 || strings.Contains(got, "after") {
		t.Fatalf("replay not rejected: %s", got)
	}
}

func TestRelayRejectsBadAgentToken(t *testing.T) {
	srv := httptest.NewServer(relay.New(testToken, fstest.MapFS{}).Handler())
	defer srv.Close()
	u, _ := AgentURL(srv.URL, "testlaptop01")
	_, resp, err := websocket.DefaultDialer.Dial(u, map[string][]string{"Authorization": {"Bearer nope"}})
	if err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("expected 401, got %v", err)
	}
}

func TestAgentURLRequiresHTTPS(t *testing.T) {
	if _, err := AgentURL("http://example.com", "x"); err == nil {
		t.Fatal("plain http to a remote host must be refused")
	}
	u, err := AgentURL("https://relay.example.com/", "abc")
	if err != nil || u != "wss://relay.example.com/agent?id=abc" {
		t.Fatalf("got %q %v", u, err)
	}
}

func TestViewerOfflineMessage(t *testing.T) {
	srv := httptest.NewServer(relay.New(testToken, fstest.MapFS{}).Handler())
	defer srv.Close()
	base := "ws" + strings.TrimPrefix(srv.URL, "http")
	ws, _, err := websocket.DefaultDialer.Dial(base+"/viewer?id=nosuchlaptop1", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, m, err := ws.ReadMessage()
	if err != nil {
		t.Fatalf("expected an offline data message, got error: %v", err)
	}
	if string(m) != "MIRXoffline" {
		t.Fatalf("want MIRXoffline, got %q", m)
	}
}

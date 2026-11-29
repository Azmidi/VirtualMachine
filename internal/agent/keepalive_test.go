package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"mirage/internal/platform"
)

// TestAgentSurvivesWithoutServerPings simulates a proxy that never forwards the
// relay's server-initiated pings. The agent must stay connected anyway, kept
// alive by its own client-initiated pings (which the server auto-pongs).
func TestAgentSurvivesWithoutServerPings(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// Read in a loop so gorilla auto-responds to the agent's pings with
		// pongs, but never send a server-initiated ping ourselves.
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	d, _ := platform.New()
	a := &Agent{RelayURL: srv.URL, ID: "keepalivetest", Token: "t", Desktop: d}
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent?id=keepalivetest"

	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { done <- a.connectOnce(ctx, wsURL) }()

	// Before the fix the agent dropped at its 90s read deadline. Give it 95s.
	select {
	case err := <-done:
		t.Fatalf("agent connection dropped after no server pings: %v", err)
	case <-time.After(95 * time.Second):
		// Still connected — good.
	}
	cancel()
}

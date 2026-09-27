package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/labstack/echo/v4"
)

func TestWebSocketLifetimeAndShutdown(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	h.wsHub = NewWSHub(h)
	e := echo.New()
	e.GET("/ws", h.HandleDashboardWS)
	server := httptest.NewServer(e)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	// Ping requires an active reader on both ends.
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()
	for i := 0; i < 3; i++ {
		if err := wsjson.Write(ctx, conn, wsSubscribeMsg{Action: "subscribe", Tab: "reports"}); err != nil {
			t.Fatal(err)
		}
		if err := conn.Ping(ctx); err != nil {
			t.Fatalf("connection did not survive handler: %v", err)
		}
	}
	done := make(chan struct{})
	go func() { h.wsHub.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("shutdown hung")
	}
}

func TestUnsupportedLiveTabs(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	for _, tab := range []string{"reports", "insights", "setup", "unknown"} {
		if _, err := h.renderFragmentHTML(context.Background(), "", wsSub{tab: tab}); err == nil {
			t.Fatalf("accepted %s", tab)
		}
	}
}

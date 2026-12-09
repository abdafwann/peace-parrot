package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abdafwann/peace-parrot/internal/voice"
	"github.com/abdafwann/peace-parrot/internal/websocket"
	gws "github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
)

// dialWS connects the way the web client does: the token rides as the
// second subprotocol after "roompeak-auth".
func dialWS(serverURL, token string) (*gws.Conn, *http.Response, error) {
	dialer := *gws.DefaultDialer
	dialer.Subprotocols = []string{wsAuthSubprotocol, token}
	return dialer.Dial("ws"+strings.TrimPrefix(serverURL, "http")+"/ws", nil)
}

func TestWebSocketTokenTransport(t *testing.T) {
	manager := newTestSessions(t, 24*time.Hour)
	token, err := manager.GenerateToken("user", "user")
	if err != nil {
		t.Fatal(err)
	}
	hub := websocket.NewHub()
	go hub.Run()
	h := NewWebSocketHandler(hub, voice.NewHandler(nil, nil), manager, nil, neverBanned{})
	e := echo.New()
	e.GET("/ws", h.HandleWebSocket)
	srv := httptest.NewServer(e)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"

	conn, resp, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatalf("subprotocol token rejected: %v", err)
	}
	conn.Close()
	if got := resp.Header.Get("Sec-WebSocket-Protocol"); got != wsAuthSubprotocol {
		t.Fatalf("selected subprotocol = %q, want %q (never the token)", got, wsAuthSubprotocol)
	}

	conn, _, err = gws.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatalf("Authorization header rejected: %v", err)
	}
	conn.Close()

	rejected := map[string]func() (*gws.Conn, *http.Response, error){
		"query string": func() (*gws.Conn, *http.Response, error) {
			return gws.DefaultDialer.Dial(wsURL+"?token="+token, nil)
		},
		"bare token subprotocol": func() (*gws.Conn, *http.Response, error) {
			dialer := *gws.DefaultDialer
			dialer.Subprotocols = []string{token}
			return dialer.Dial(wsURL, nil)
		},
		"wrong subprotocol name": func() (*gws.Conn, *http.Response, error) {
			dialer := *gws.DefaultDialer
			dialer.Subprotocols = []string{"chat", token}
			return dialer.Dial(wsURL, nil)
		},
	}
	for name, dial := range rejected {
		conn, resp, err := dial()
		if err == nil {
			conn.Close()
			t.Errorf("%s: connection accepted", name)
			continue
		}
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: response %v, want 401", name, resp)
		}
	}
}

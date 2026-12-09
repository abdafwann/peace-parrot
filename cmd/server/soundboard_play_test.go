package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abdafwann/peace-parrot/internal/soundboard"
	"github.com/abdafwann/peace-parrot/internal/voice"
	"github.com/abdafwann/peace-parrot/internal/websocket"
	gws "github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
)

type fakeSounds map[string]*soundboard.SoundboardItem

func (f fakeSounds) GetByID(id string) (*soundboard.SoundboardItem, error) { return f[id], nil }

// soundEvents collects soundboard_play payloads received within the window.
func soundEvents(t *testing.T, conn *gws.Conn, window time.Duration) []map[string]string {
	t.Helper()
	var got []map[string]string
	deadline := time.Now().Add(window)
	for {
		_ = conn.SetReadDeadline(deadline)
		var event websocket.Message
		if err := conn.ReadJSON(&event); err != nil {
			return got
		}
		if event.Type != "soundboard_play" {
			continue
		}
		var payload map[string]string
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		got = append(got, payload)
	}
}

func TestSoundboardPlayResolvesSoundOnServer(t *testing.T) {
	manager := newTestSessions(t, time.Hour)
	hub := websocket.NewHub()
	go hub.Run()
	voiceHandler := voice.NewHandler(nil, nil)
	ws := NewWebSocketHandler(hub, voiceHandler, manager, nil, neverBanned{})
	ws.SetSoundboard(fakeSounds{"custom-1": {ID: "custom-1", Name: "Horn", CustomURL: "/uploads/horn.mp3"}})
	e := echo.New()
	e.GET("/ws", ws.HandleWebSocket)
	srv := httptest.NewServer(e)
	defer srv.Close()

	dial := func(userID string) *gws.Conn {
		token, _ := manager.GenerateToken(userID, userID)
		conn, _, err := dialWS(srv.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	alice, bob, carol := dial("alice"), dial("bob"), dial("carol")
	voiceHandler.GetManager().Join("v1", "alice")
	voiceHandler.GetManager().Join("v1", "bob")

	play := func(conn *gws.Conn, payload string) {
		t.Helper()
		if err := conn.WriteJSON(map[string]interface{}{"type": "soundboard_play", "payload": json.RawMessage(payload)}); err != nil {
			t.Fatal(err)
		}
	}
	// carol is not in the voice channel, so her play is dropped.
	play(carol, `{"soundId":"airhorn","channelId":"v1"}`)
	// alice's client-supplied URL is ignored; the second play is rate limited.
	play(alice, `{"soundId":"custom-1","channelId":"v1","soundUrl":"https://evil.example/x.mp3"}`)
	play(alice, `{"soundId":"airhorn","channelId":"v1"}`)

	for name, conn := range map[string]*gws.Conn{"alice": alice, "bob": bob} {
		events := soundEvents(t, conn, 500*time.Millisecond)
		if len(events) != 1 {
			t.Fatalf("%s got %d soundboard events, want 1: %+v", name, len(events), events)
		}
		if ev := events[0]; ev["soundUrl"] != "/uploads/horn.mp3" || ev["userId"] != "alice" || ev["soundName"] != "Horn" {
			t.Fatalf("%s got %+v", name, ev)
		}
	}
	if events := soundEvents(t, carol, 200*time.Millisecond); len(events) != 0 {
		t.Fatalf("non-participant received %+v", events)
	}
}

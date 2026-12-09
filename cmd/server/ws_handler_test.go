package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/channel"
	"github.com/abdafwann/peace-parrot/internal/database"
	"github.com/abdafwann/peace-parrot/internal/moderation"
	"github.com/abdafwann/peace-parrot/internal/server"
	"github.com/abdafwann/peace-parrot/internal/user"
	"github.com/abdafwann/peace-parrot/internal/voice"
	"github.com/abdafwann/peace-parrot/internal/websocket"
	dbpkg "github.com/abdafwann/peace-parrot/pkg/database"
	gws "github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
)

type banDuringRegistration struct{ calls atomic.Int32 }

func (b *banDuringRegistration) IsUserBanned(string) (bool, error) {
	if b.calls.Add(1) > 1 {
		time.Sleep(50 * time.Millisecond)
		return true, nil
	}
	return false, nil
}

func TestWebSocketClosesIfBanOccursDuringRegistration(t *testing.T) {
	checker := &banDuringRegistration{}
	manager := newTestSessions(t, 24*time.Hour)
	token, err := manager.GenerateToken("user", "user")
	if err != nil {
		t.Fatal(err)
	}
	hub := websocket.NewHub()
	go hub.Run()
	h := NewWebSocketHandler(hub, voice.NewHandler(nil, nil), manager, nil, checker)
	e := echo.New()
	e.GET("/ws", h.HandleWebSocket)
	srv := httptest.NewServer(e)
	defer srv.Close()
	conn, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			if netErr, ok := err.(interface{ Timeout() bool }); ok && netErr.Timeout() {
				t.Fatal("connection remained open after ban")
			}
			break
		} else {
			t.Fatal("received private events before ban recheck completed")
		}
	}
	if checker.calls.Load() < 2 {
		t.Fatal("ban was not rechecked after registration")
	}
}

type neverBanned struct{}

func (neverBanned) IsUserBanned(string) (bool, error) { return false, nil }

func TestWebSocketDoesNotBroadcastUnpersistedReactions(t *testing.T) {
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
	conn, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, msg := range []websocket.Message{
		{Type: "channel_join", ChannelID: "room", Payload: json.RawMessage(`{"channelId":"room"}`)},
		{Type: "reaction_add", Payload: json.RawMessage(`{"messageId":"m","channelId":"room","emoji":"👍"}`)},
		{Type: "reaction_remove", Payload: json.RawMessage(`{"messageId":"m","channelId":"room","emoji":"👍"}`)},
		{Type: "typing_stop", ChannelID: "room", Payload: json.RawMessage(`{"channelId":"room"}`)},
	} {
		if err := conn.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var received websocket.Message
		if err := conn.ReadJSON(&received); err != nil {
			t.Fatal(err)
		}
		if received.Type == "reaction_add" || received.Type == "reaction_remove" || received.Type == "reaction_changed" {
			t.Fatalf("unpersisted reaction was broadcast: %s", received.Type)
		}
		if received.Type == "typing_stop" {
			break
		}
	}
}

type voiceChannel struct{}

func (voiceChannel) GetChannelByID(id string) (*channel.Channel, error) {
	kind := "voice"
	if id == "text-room" {
		kind = "text"
	}
	return &channel.Channel{ID: id, Type: kind}, nil
}

type notMuted struct{}

func (notMuted) IsUserMuted(string) (bool, error) { return false, nil }

func TestInvalidVoiceSwitchKeepsCurrentSession(t *testing.T) {
	v := voice.NewHandler(nil, nil)
	v.SetBanChecker(neverBanned{})
	v.SetMuteChecker(notMuted{})
	v.SetChannelChecker(voiceChannel{})
	h := NewWebSocketHandler(nil, v, nil, nil, neverBanned{})
	client := &websocket.Client{ID: "connection", UserID: "user", Username: "user"}
	h.handleMessage(client, &websocket.Message{Type: "voice_join", Payload: json.RawMessage(`{"channelId":"room"}`)})
	h.handleMessage(client, &websocket.Message{Type: "voice_join", Payload: json.RawMessage(`{"channelId":"text-room"}`)})
	if _, ok := v.GetManager().GetParticipant("room", "user"); !ok {
		t.Fatal("invalid switch removed the original voice session")
	}
}

func TestClosingAnotherSocketDoesNotRemoveVoice(t *testing.T) {
	manager := newTestSessions(t, 24*time.Hour)
	token, err := manager.GenerateToken("user", "user")
	if err != nil {
		t.Fatal(err)
	}
	hub := websocket.NewHub()
	go hub.Run()
	left := make(chan struct{}, 1)
	v := voice.NewHandler(nil, func(event string, _ interface{}) {
		if event == "user_left_voice" {
			left <- struct{}{}
		}
	})
	v.SetBanChecker(neverBanned{})
	v.SetMuteChecker(notMuted{})
	v.SetChannelChecker(voiceChannel{})
	h := NewWebSocketHandler(hub, v, manager, nil, neverBanned{})
	e := echo.New()
	e.GET("/ws", h.HandleWebSocket)
	srv := httptest.NewServer(e)
	defer srv.Close()
	first, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.WriteJSON(websocket.Message{Type: "voice_join", Payload: json.RawMessage(`{"channelId":"room"}`)}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		if _, ok := v.GetManager().GetParticipant("room", "user"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("voice join timed out")
		}
		time.Sleep(time.Millisecond)
	}
	_ = second.Close()
	select {
	case <-left:
		t.Fatal("closing another socket removed voice")
	case <-time.After(250 * time.Millisecond):
	}
	if _, ok := v.GetManager().GetParticipant("room", "user"); !ok {
		t.Fatal("voice participant missing")
	}
}

func TestVoiceSignalingReachesOnlyOwner(t *testing.T) {
	manager := newTestSessions(t, 24*time.Hour)
	token, err := manager.GenerateToken("user", "user")
	if err != nil {
		t.Fatal(err)
	}
	hub := websocket.NewHub()
	go hub.Run()
	v := voice.NewHandler(nil, nil)
	v.SetBanChecker(neverBanned{})
	v.SetMuteChecker(notMuted{})
	v.SetChannelChecker(voiceChannel{})
	h := NewWebSocketHandler(hub, v, manager, nil, neverBanned{})
	e := echo.New()
	e.GET("/ws", h.HandleWebSocket)
	srv := httptest.NewServer(e)
	defer srv.Close()
	owner, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	other, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := owner.WriteJSON(websocket.Message{Type: "voice_join", Payload: json.RawMessage(`{"channelId":"room"}`)}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		h.voiceMu.Lock()
		joined := h.voiceOwners["user"] != ""
		h.voiceMu.Unlock()
		if joined {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("voice join timed out")
		}
		time.Sleep(time.Millisecond)
	}
	h.sendVoiceSignal("user", "webrtc_ice", map[string]string{"candidate": "test"})
	readSignal := func(conn *gws.Conn) bool {
		_ = conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		for {
			var message websocket.Message
			if err := conn.ReadJSON(&message); err != nil {
				return false
			}
			if message.Type == "webrtc_ice" {
				return true
			}
		}
	}
	if !readSignal(owner) {
		t.Fatal("voice owner did not receive signaling")
	}
	if readSignal(other) {
		t.Fatal("non-owner received voice signaling")
	}
}

func TestVoiceSnapshotIsOrderedAfterPriorEvents(t *testing.T) {
	hub := websocket.NewHub()
	go hub.Run()
	manager := newTestSessions(t, 24*time.Hour)
	token, err := manager.GenerateToken("user", "user")
	if err != nil {
		t.Fatal(err)
	}
	v := voice.NewHandler(nil, nil)
	h := NewWebSocketHandler(hub, v, manager, nil, neverBanned{})
	e := echo.New()
	e.GET("/ws", h.HandleWebSocket)
	srv := httptest.NewServer(e)
	defer srv.Close()
	conn, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	for {
		var msg websocket.Message
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type == "presence_sync" {
			break
		}
	}
	client := hub.GetClientByUserID("user")
	hub.BroadcastAll("voice_state_update", map[string]bool{"selfMuted": true})
	hub.QueueToClient(client.ID, "voice_room_state", map[string]string{"channelId": "room"})
	var got []string
	for len(got) < 2 {
		var msg websocket.Message
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type == "voice_state_update" || msg.Type == "voice_room_state" {
			got = append(got, msg.Type)
		}
	}
	if got[0] != "voice_state_update" || got[1] != "voice_room_state" {
		t.Fatalf("out of order: %v", got)
	}
}

func TestWebSocketClosesWhenTokenExpires(t *testing.T) {
	db := newTestDB(t)
	manager := auth.NewSessionManager(db, time.Hour)
	token, err := manager.GenerateToken("user", "user")
	if err != nil {
		t.Fatal(err)
	}
	hub := websocket.NewHub()
	go hub.Run()
	h := NewWebSocketHandler(hub, voice.NewHandler(nil, nil), manager, nil, neverBanned{})
	h.sessionRecheck = 100 * time.Millisecond
	// Expire the session once the socket is open.
	time.AfterFunc(500*time.Millisecond, func() { _, _ = db.Exec(`UPDATE sessions SET expires_at = 1`) })
	e := echo.New()
	e.GET("/ws", h.HandleWebSocket)
	srv := httptest.NewServer(e)
	defer srv.Close()
	conn, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			if netErr, ok := err.(interface{ Timeout() bool }); ok && netErr.Timeout() {
				t.Fatal("expired connection remained open")
			}
			if !gws.IsCloseError(err, gws.ClosePolicyViolation) {
				t.Fatalf("close error = %v, want policy violation", err)
			}
			break
		}
	}
}

func TestBanDisconnectsActiveWebSocket(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	if err := database.RunMigrations(dbPath, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	db, err := dbpkg.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	users := user.NewStore(db)
	admin := &user.User{Username: "admin", PasswordHash: "unused"}
	member := &user.User{Username: "member", PasswordHash: "unused"}
	if err := users.CreateUser(admin); err != nil {
		t.Fatal(err)
	}
	if err := users.CreateUser(member); err != nil {
		t.Fatal(err)
	}
	bans := moderation.NewStore(db)
	manager := newTestSessions(t, 24*time.Hour)
	memberToken, _ := manager.GenerateToken(member.ID, member.Username)
	adminToken, _ := manager.GenerateToken(admin.ID, admin.Username)
	hub := websocket.NewHub()
	go hub.Run()
	voiceHandler := voice.NewHandler(nil, nil)
	ws := NewWebSocketHandler(hub, voiceHandler, manager, nil, bans)
	serverHandler := server.NewHandler(nil, users, bans, hub)
	e := echo.New()
	e.GET("/ws", ws.HandleWebSocket)
	e.POST("/ban/:userId", serverHandler.BanUser, auth.AuthMiddleware(manager, bans), auth.RequireAdminMiddleware(users))
	httpServer := httptest.NewServer(e)
	defer httpServer.Close()
	conn, _, err := dialWS(httpServer.URL, memberToken)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/ban/"+member.ID, nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+adminToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ban status = %d", resp.StatusCode)
	}
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			if netErr, ok := err.(interface{ Timeout() bool }); ok && netErr.Timeout() {
				t.Fatal("banned user's connection remained open")
			}
			if !gws.IsCloseError(err, gws.ClosePolicyViolation) {
				t.Fatalf("close error = %v, want policy violation", err)
			}
			break
		}
	}
}

func TestKickDeliversReasonThenClosesWebSocket(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	if err := database.RunMigrations(dbPath, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	db, err := dbpkg.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	users := user.NewStore(db)
	admin := &user.User{Username: "admin", PasswordHash: "unused"}
	member := &user.User{Username: "member", PasswordHash: "unused"}
	if err := users.CreateUser(admin); err != nil {
		t.Fatal(err)
	}
	if err := users.CreateUser(member); err != nil {
		t.Fatal(err)
	}
	bans := moderation.NewStore(db)
	manager := newTestSessions(t, 24*time.Hour)
	memberToken, _ := manager.GenerateToken(member.ID, member.Username)
	adminToken, _ := manager.GenerateToken(admin.ID, admin.Username)
	hub := websocket.NewHub()
	go hub.Run()
	voiceHandler := voice.NewHandler(nil, nil)
	ws := NewWebSocketHandler(hub, voiceHandler, manager, nil, bans)
	serverHandler := server.NewHandler(nil, users, bans, hub)
	e := echo.New()
	e.GET("/ws", ws.HandleWebSocket)
	e.POST("/kick/:userId", serverHandler.KickUser, auth.AuthMiddleware(manager, bans), auth.RequireAdminMiddleware(users))
	httpServer := httptest.NewServer(e)
	defer httpServer.Close()
	conn, _, err := dialWS(httpServer.URL, memberToken)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/kick/"+member.ID, nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+adminToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kick status = %d", resp.StatusCode)
	}
	sawReason := false
	for {
		var event websocket.Message
		if err := conn.ReadJSON(&event); err != nil {
			if netErr, ok := err.(interface{ Timeout() bool }); ok && netErr.Timeout() {
				t.Fatal("kicked user's connection remained open")
			}
			if !sawReason {
				t.Fatal("connection closed before force_disconnect was delivered")
			}
			if !gws.IsCloseError(err, gws.ClosePolicyViolation) {
				t.Fatalf("close error = %v, want policy violation", err)
			}
			break
		}
		if event.Type == "force_disconnect" {
			sawReason = true
		}
	}
}

func TestWebSocketRejectsBannedUser(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	if err := database.RunMigrations(dbPath, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	db, err := dbpkg.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	member := &user.User{Username: "member", PasswordHash: "unused"}
	if err := user.NewStore(db).CreateUser(member); err != nil {
		t.Fatal(err)
	}
	if err := moderation.NewStore(db).BanUser(member.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	manager := newTestSessions(t, 24*time.Hour)
	token, err := manager.GenerateToken(member.ID, member.Username)
	if err != nil {
		t.Fatal(err)
	}
	h := NewWebSocketHandler(nil, nil, manager, nil, moderation.NewStore(db))
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set("Sec-WebSocket-Protocol", "roompeak-auth, "+token)
	rec := httptest.NewRecorder()
	_ = h.HandleWebSocket(e.NewContext(req, rec))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestPanicInWebSocketHandlerIsRecovered(t *testing.T) {
	// A nil message handler makes the "message" event panic on a nil pointer.
	h := NewWebSocketHandler(nil, voice.NewHandler(nil, nil), nil, nil, neverBanned{})
	client := &websocket.Client{ID: "connection", UserID: "user", Username: "user"}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic escaped the WebSocket handler: %v", r)
		}
	}()
	h.safeHandleMessage(client, &websocket.Message{Type: "typing_start", Payload: json.RawMessage(`{"channelId":"c"}`)})
}

// newTestSessions returns a session manager backed by a fresh database.
func newTestSessions(t *testing.T, ttl time.Duration) *auth.SessionManager {
	t.Helper()
	return auth.NewSessionManager(newTestDB(t), ttl)
}

// newTestDB returns a fresh, migrated database.
func newTestDB(t *testing.T) *dbpkg.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	if err := database.RunMigrations(dbPath, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	db, err := dbpkg.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestLogoutClosesOnlyThatSessionsWebSocket(t *testing.T) {
	sessions := newTestSessions(t, time.Hour)
	hub := websocket.NewHub()
	go hub.Run()
	ws := NewWebSocketHandler(hub, voice.NewHandler(nil, nil), sessions, nil, neverBanned{})
	authHandler := auth.NewAuthHandler(nil, nil, sessions, neverBanned{})
	authHandler.SetSocketCloser(hub)
	e := echo.New()
	e.GET("/ws", ws.HandleWebSocket)
	e.POST("/logout", authHandler.Logout, auth.AuthMiddleware(sessions, neverBanned{}))
	srv := httptest.NewServer(e)
	defer srv.Close()

	laptop, _ := sessions.GenerateToken("user", "user")
	phone, _ := sessions.GenerateToken("user", "user")
	dial := func(token string) *gws.Conn {
		conn, _, err := dialWS(srv.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	laptopConn, phoneConn := dial(laptop), dial(phone)

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/logout", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+laptop)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d", resp.StatusCode)
	}

	_ = laptopConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := laptopConn.ReadMessage(); err != nil {
			if !gws.IsCloseError(err, gws.ClosePolicyViolation) {
				t.Fatalf("logged-out socket error = %v, want policy violation close", err)
			}
			break
		}
	}
	if _, err := sessions.ValidateToken(laptop); err == nil {
		t.Fatal("logged-out token still valid")
	}
	if _, err := sessions.ValidateToken(phone); err != nil {
		t.Fatalf("other session was revoked: %v", err)
	}
	_ = phoneConn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, _, err := phoneConn.ReadMessage(); err != nil {
		if netErr, ok := err.(interface{ Timeout() bool }); !ok || !netErr.Timeout() {
			t.Fatalf("other session's socket closed: %v", err)
		}
	}
	if _, _, err := dialWS(srv.URL, laptop); err == nil {
		t.Fatal("revoked token opened a WebSocket")
	}
}

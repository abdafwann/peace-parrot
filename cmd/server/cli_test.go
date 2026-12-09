package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/user"
	"github.com/abdafwann/peace-parrot/internal/voice"
	"github.com/abdafwann/peace-parrot/internal/websocket"
	gws "github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
	"golang.org/x/crypto/bcrypt"
)

func TestResetPasswordSetsUsablePasswordAndEndsSessions(t *testing.T) {
	db := newTestDB(t)
	sessions := auth.NewSessionManager(db, time.Hour)
	users := user.NewStore(db)
	u := &user.User{Username: "locked", PasswordHash: "x"}
	if err := users.CreateFirstAdmin(u); err != nil {
		t.Fatal(err)
	}
	token, _ := sessions.GenerateToken(u.ID, u.Username)

	password, err := resetPassword(users, sessions, "LOCKED")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.ValidatePassword(password); err != nil {
		t.Fatalf("generated password %q is invalid: %v", password, err)
	}
	stored, _ := users.GetUserByID(u.ID)
	if bcrypt.CompareHashAndPassword([]byte(stored.PasswordHash), []byte(password)) != nil {
		t.Fatal("stored hash does not match the new password")
	}
	if _, err := sessions.ValidateToken(token); err == nil {
		t.Fatal("session survived a password reset")
	}
	if _, err := resetPassword(users, sessions, "nobody"); err == nil {
		t.Fatal("reset an unknown user")
	}
}

func TestResetPasswordRefusesMissingDatabase(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.db")
	t.Setenv("DB_PATH", missing)
	var out, errOut bytes.Buffer
	if code := runCLI([]string{"reset-password", "admin"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "database not found") {
		t.Fatalf("code=%d stderr=%q", code, errOut.String())
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("reset-password created a database file")
	}
}

func TestCLIRejectsUnknownCommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runCLI([]string{"drop-tables"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "reset-password") {
		t.Fatalf("code=%d stderr=%q", code, errOut.String())
	}
	if code := runCLI([]string{"help"}, &out, &errOut); code != 0 {
		t.Fatalf("help exit code %d", code)
	}
}

func TestWebSocketClosesWhenSessionRevokedElsewhere(t *testing.T) {
	sessions := newTestSessions(t, time.Hour)
	hub := websocket.NewHub()
	go hub.Run()
	ws := NewWebSocketHandler(hub, voice.NewHandler(nil, nil), sessions, nil, neverBanned{})
	ws.sessionRecheck = 100 * time.Millisecond
	e := echo.New()
	e.GET("/ws", ws.HandleWebSocket)
	srv := httptest.NewServer(e)
	defer srv.Close()
	token, _ := sessions.GenerateToken("user", "user")
	conn, _, err := dialWS(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Simulates the reset-password command, which runs in another process
	// and cannot reach this hub.
	if err := sessions.RevokeUser("user"); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			if !gws.IsCloseError(err, gws.ClosePolicyViolation) {
				t.Fatalf("got %v, want policy-violation close", err)
			}
			return
		}
	}
}

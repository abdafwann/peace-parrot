package testing

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/database"
	pkgdb "github.com/abdafwann/peace-parrot/pkg/database"
	"github.com/labstack/echo/v4"
)

func newSessionDB(t *testing.T) *pkgdb.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.db")
	if err := database.RunMigrations(path, "../migrations"); err != nil {
		t.Fatal(err)
	}
	db, err := pkgdb.New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestSessionTokensAreOpaqueAndStoredHashed(t *testing.T) {
	db := newSessionDB(t)
	mgr := auth.NewSessionManager(db, time.Hour)
	token, err := mgr.GenerateToken("user123", "testuser")
	if err != nil {
		t.Fatal(err)
	}
	if len(token) < 40 || strings.Count(token, ".") != 0 {
		t.Fatalf("token does not look opaque: %q", token)
	}
	var stored string
	if err := db.QueryRow(`SELECT id FROM sessions WHERE user_id = 'user123'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(token))
	if stored == token || stored != hex.EncodeToString(sum[:]) {
		t.Fatalf("stored session id %q is not the token hash", stored)
	}
	claims, err := mgr.ValidateToken(token)
	if err != nil || claims.UserID != "user123" || claims.Username != "testuser" {
		t.Fatalf("claims=%+v err=%v", claims, err)
	}
	for _, bad := range []string{"", "random", stored, strings.Repeat("a", 200)} {
		if _, err := mgr.ValidateToken(bad); err != auth.ErrTokenInvalid {
			t.Errorf("ValidateToken(%q) = %v, want ErrTokenInvalid", bad, err)
		}
	}
}

func TestSessionExpiresAndIsCleanedUp(t *testing.T) {
	db := newSessionDB(t)
	mgr := auth.NewSessionManager(db, time.Second)
	token, _ := mgr.GenerateToken("user", "user")
	stale, _ := mgr.GenerateToken("other", "other")
	time.Sleep(1100 * time.Millisecond)
	if _, err := mgr.ValidateToken(token); err != auth.ErrTokenExpired {
		t.Fatalf("expired token error = %v", err)
	}
	if err := mgr.DeleteExpired(); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d expired sessions left", n)
	}
	if _, err := mgr.ValidateToken(stale); err != auth.ErrTokenInvalid {
		t.Fatalf("deleted token error = %v", err)
	}
}

func TestLogoutAllAndBanRevokeSessions(t *testing.T) {
	e, _, sessions, cleanup := setupTestServer(t)
	defer cleanup()
	admin, _ := registerHelper(t, e, "sessadmin", "Password123!", "Admin", "")
	invite := createInviteHelper(t, e, admin, 1)
	member, memberUser := registerHelper(t, e, "sessmember", "Password123!", "Member", invite)
	memberSecond, _ := sessions.GenerateToken(memberUser.ID, memberUser.Username)
	post := func(path, token string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("POST %s = %d, want %d: %s", path, rec.Code, want, rec.Body.String())
		}
	}

	post("/api/auth/logout", member, http.StatusNoContent)
	post("/api/auth/logout", member, http.StatusUnauthorized)
	if _, err := sessions.ValidateToken(memberSecond); err != nil {
		t.Fatalf("logout ended another device's session: %v", err)
	}
	post("/api/auth/logout-all", memberSecond, http.StatusNoContent)
	if _, err := sessions.ValidateToken(memberSecond); err == nil {
		t.Fatal("logout-all left a session alive")
	}

	fresh, _ := sessions.GenerateToken(memberUser.ID, memberUser.Username)
	post("/api/server/bans/"+memberUser.ID, admin, http.StatusOK)
	if _, err := sessions.ValidateToken(fresh); err == nil {
		t.Fatal("ban left a session alive")
	}
	if _, err := sessions.ValidateToken(admin); err != nil {
		t.Fatalf("admin session affected: %v", err)
	}
}

func TestChangePasswordKeepsOnlyCurrentSession(t *testing.T) {
	e, _, sessions, cleanup := setupTestServer(t)
	defer cleanup()
	current, u := registerHelper(t, e, "pwuser", "Password123!", "Pw", "")
	other, _ := sessions.GenerateToken(u.ID, u.Username)
	change := func(body string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/auth/password", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+current)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s = %d, want %d: %s", body, rec.Code, want, rec.Body.String())
		}
	}
	login := func(password string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"pwuser","password":"`+password+`"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}

	change(`{"currentPassword":"WrongPass1!","newPassword":"NewPassword9!"}`, http.StatusBadRequest)
	change(`{"currentPassword":"Password123!","newPassword":"short"}`, http.StatusBadRequest)
	change(`{"currentPassword":"Password123!","newPassword":"Password123!"}`, http.StatusBadRequest)
	change(`{"currentPassword":"Password123!","newPassword":"NewPassword9!"}`, http.StatusNoContent)

	if _, err := sessions.ValidateToken(current); err != nil {
		t.Fatalf("current session ended: %v", err)
	}
	if _, err := sessions.ValidateToken(other); err == nil {
		t.Fatal("other session survived a password change")
	}
	if got := login("Password123!"); got != http.StatusUnauthorized {
		t.Fatalf("old password login = %d", got)
	}
	if got := login("NewPassword9!"); got != http.StatusOK {
		t.Fatalf("new password login = %d", got)
	}
}

func TestSessionsSlideWhileUsedAndExpireWhenIdle(t *testing.T) {
	db := newSessionDB(t)
	mgr := auth.NewSessionManager(db, 2*time.Second)
	token, _ := mgr.GenerateToken("user", "user")
	// Used every 700ms for 3s (longer than the TTL): stays valid.
	for i := 0; i < 5; i++ {
		time.Sleep(700 * time.Millisecond)
		if _, err := mgr.ValidateToken(token); err != nil {
			t.Fatalf("active session expired after %v: %v", time.Duration(i+1)*700*time.Millisecond, err)
		}
	}
	// Idle for longer than the TTL: expires.
	time.Sleep(2100 * time.Millisecond)
	if _, err := mgr.ValidateToken(token); err != auth.ErrTokenExpired {
		t.Fatalf("idle session error = %v, want ErrTokenExpired", err)
	}
}

func TestSessionsPerUserAreCappedLeastRecentlyUsedFirst(t *testing.T) {
	db := newSessionDB(t)
	sessions := auth.NewSessionManager(db, time.Hour)

	otherToken, err := sessions.GenerateToken("other", "other")
	if err != nil {
		t.Fatal(err)
	}
	tokens := make([]string, auth.MaxSessionsPerUser)
	for i := range tokens {
		if tokens[i], err = sessions.GenerateToken("capped", "capped"); err != nil {
			t.Fatal(err)
		}
	}
	// The oldest session was used recently, so it is renewed past the others.
	if _, err := db.Exec(`UPDATE sessions SET expires_at = expires_at + 600 WHERE id = ?`, hashTokenForTest(tokens[0])); err != nil {
		t.Fatal(err)
	}

	newest, err := sessions.GenerateToken("capped", "capped")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := sessions.ValidateToken(tokens[1]); err == nil {
		t.Fatal("least recently used session survived the cap")
	}
	for _, token := range []string{tokens[0], tokens[2], newest, otherToken} {
		if _, err := sessions.ValidateToken(token); err != nil {
			t.Fatalf("session should still be valid: %v", err)
		}
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id = 'capped'`).Scan(&count); err != nil || count != auth.MaxSessionsPerUser {
		t.Fatalf("capped user has %d sessions (%v), want %d", count, err, auth.MaxSessionsPerUser)
	}
}

func hashTokenForTest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

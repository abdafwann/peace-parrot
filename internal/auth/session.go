package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/abdafwann/peace-parrot/pkg/database"
)

var (
	ErrTokenExpired = errors.New("token has expired")
	ErrTokenInvalid = errors.New("token is invalid")
)

// Claims describes the session behind a bearer token.
type Claims struct {
	SessionID string
	UserID    string
	Username  string
	ExpiresAt time.Time
}

// SessionManager issues opaque bearer tokens backed by the sessions table.
// Only a hash of each token is stored, so a database leak does not expose
// usable tokens, and any session can be revoked immediately. Sessions slide:
// using one renews it, so it only expires after ttl without use.
type SessionManager struct {
	db         *database.DB
	ttl        time.Duration
	maxPerUser int
}

// MaxSessionsPerUser bounds how many sessions one account keeps. Signing in
// beyond it ends the least recently used session, so repeated logins (or a
// leaked password used in a loop) cannot grow the table without limit.
const MaxSessionsPerUser = 10

// NewSessionManager creates a session manager whose tokens live for ttl.
func NewSessionManager(db *database.DB, ttl time.Duration) *SessionManager {
	return &SessionManager{db: db, ttl: ttl, maxPerUser: MaxSessionsPerUser}
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// GenerateToken creates a session for the user and returns its bearer token.
func (m *SessionManager) GenerateToken(userID, username string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now()
	tx, err := m.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(
		`INSERT INTO sessions (id, user_id, username, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		hashToken(token), userID, username, now.Unix(), now.Add(m.ttl).Unix(),
	); err != nil {
		return "", err
	}
	// expires_at moves forward on use, so it orders sessions by last use;
	// rowid breaks ties between sessions created in the same second.
	if _, err := tx.Exec(`
		DELETE FROM sessions WHERE user_id = ? AND id NOT IN (
			SELECT id FROM sessions WHERE user_id = ?
			ORDER BY expires_at DESC, rowid DESC LIMIT ?
		)`, userID, userID, m.maxPerUser); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

// ValidateToken returns the live session for a bearer token.
func (m *SessionManager) ValidateToken(token string) (*Claims, error) {
	if token == "" || len(token) > 128 {
		return nil, ErrTokenInvalid
	}
	claims := &Claims{SessionID: hashToken(token)}
	var expiresAt int64
	err := m.db.QueryRow(
		`SELECT user_id, username, expires_at FROM sessions WHERE id = ?`, claims.SessionID,
	).Scan(&claims.UserID, &claims.Username, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, err
	}
	claims.ExpiresAt = time.Unix(expiresAt, 0)
	now := time.Now()
	if !now.Before(claims.ExpiresAt) {
		_, _ = m.db.Exec(`DELETE FROM sessions WHERE id = ?`, claims.SessionID)
		return nil, ErrTokenExpired
	}
	// Renew once less than half the lifetime remains, so active users are
	// never signed out mid-use and the row is written rarely.
	if claims.ExpiresAt.Sub(now) < m.ttl/2 {
		renewed := now.Add(m.ttl)
		if _, err := m.db.Exec(`UPDATE sessions SET expires_at = ? WHERE id = ?`, renewed.Unix(), claims.SessionID); err == nil {
			claims.ExpiresAt = renewed
		}
	}
	return claims, nil
}

// RevokeSession ends one session.
func (m *SessionManager) RevokeSession(sessionID string) error {
	_, err := m.db.Exec(`DELETE FROM sessions WHERE id = ?`, sessionID)
	return err
}

// RevokeUser ends every session of a user.
func (m *SessionManager) RevokeUser(userID string) error {
	_, err := m.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// RevokeUserExcept ends every session of a user except keepSessionID.
func (m *SessionManager) RevokeUserExcept(userID, keepSessionID string) error {
	_, err := m.db.Exec(`DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keepSessionID)
	return err
}

// DeleteExpired removes sessions past their expiry.
func (m *SessionManager) DeleteExpired() error {
	_, err := m.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, time.Now().Unix())
	return err
}

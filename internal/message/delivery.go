package message

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrMessageRequestConflict = errors.New("message request ID already used for different content")

// CreateIdempotent atomically saves a message and an immutable request fingerprint.
func (s *Store) CreateIdempotent(msg *Message, requestID string) (*Message, bool, error) {
	attachments := msg.Attachments
	if attachments == nil {
		attachments = []Attachment{}
	}
	encoded, err := json.Marshal(struct {
		ChannelID   string       `json:"channelId"`
		Content     string       `json:"content"`
		Attachments []Attachment `json:"attachments"`
	}{msg.ChannelID, msg.Content, attachments})
	if err != nil {
		return nil, false, err
	}
	hash := sha256.Sum256(encoded)
	fingerprint := hex.EncodeToString(hash[:])
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var existingID, existingFingerprint string
	err = tx.QueryRow(`SELECT message_id, fingerprint FROM message_requests WHERE author_id = ? AND request_id = ?`, msg.AuthorID, requestID).Scan(&existingID, &existingFingerprint)
	if err == nil {
		if existingFingerprint != fingerprint {
			return nil, false, ErrMessageRequestConflict
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		existing, err := s.GetMessageByID(existingID)
		return existing, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	msg.ID = uuid.NewString()
	msg.CreatedAt = time.Now().UTC()
	attachmentsJSON, err := json.Marshal(attachments)
	if err != nil {
		return nil, false, err
	}
	_, err = tx.Exec(`INSERT INTO messages (id, channel_id, author_id, content, attachments, created_at) VALUES (?, ?, ?, ?, ?, ?)`, msg.ID, msg.ChannelID, msg.AuthorID, msg.Content, string(attachmentsJSON), msg.CreatedAt)
	if err != nil {
		return nil, false, err
	}
	_, err = tx.Exec(`INSERT INTO message_requests (author_id, request_id, fingerprint, message_id) VALUES (?, ?, ?, ?)`, msg.AuthorID, requestID, fingerprint, msg.ID)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	created, err := s.GetMessageByID(msg.ID)
	return created, true, err
}

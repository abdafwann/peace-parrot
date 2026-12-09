package message

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/abdafwann/peace-parrot/pkg/database"
	"github.com/google/uuid"
)

// Constants
const (
	MaxMessageLength = 4000
	DefaultPageSize  = 50
	MaxPageSize      = 100
)

// ErrMessageNotFound indicates message doesn't exist
var ErrMessageNotFound = errors.New("message not found")

// ErrNotAuthorized indicates user is not allowed to perform action
var ErrNotAuthorized = errors.New("not authorized")

// Store handles message database operations
type Store struct {
	db *database.DB
}

// NewStore creates a new message store
func NewStore(db *database.DB) *Store {
	return &Store{db: db}
}

// Attachment represents an uploaded media/file attached to a message
type Attachment struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	Type     string `json:"type"` // "image", "video", "audio", "file"
	MimeType string `json:"mimeType"`
}

// Message represents a message in the database
type Message struct {
	ID              string
	ChannelID       string
	AuthorID        string
	AuthorName      string
	AuthorAvatarURL string
	Content         string
	Attachments     []Attachment
	CreatedAt       time.Time
	EditedAt        *time.Time
	DeletedAt       *time.Time
}

// CreateMessage creates a new message
func (s *Store) CreateMessage(msg *Message) error {
	if msg.ID == "" {
		msg.ID = uuid.New().String()
	}
	now := time.Now().UTC()
	msg.CreatedAt = now

	attachmentsJSON := "[]"
	if len(msg.Attachments) > 0 {
		if bytes, err := json.Marshal(msg.Attachments); err == nil {
			attachmentsJSON = string(bytes)
		}
	}

	query := `
		INSERT INTO messages (id, channel_id, author_id, content, attachments, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`

	_, err := s.db.Exec(query,
		msg.ID,
		msg.ChannelID,
		msg.AuthorID,
		msg.Content,
		attachmentsJSON,
		msg.CreatedAt,
	)
	return err
}

// GetMessageByID retrieves a message by ID
func (s *Store) GetMessageByID(id string) (*Message, error) {
	query := `
		SELECT m.id, m.channel_id, m.author_id, COALESCE(u.display_name, u.username, 'User'), COALESCE(u.avatar_url, ''), m.content, COALESCE(m.attachments, '[]'), m.created_at, m.edited_at, m.deleted_at
		FROM messages m
		LEFT JOIN users u ON m.author_id = u.id
		WHERE m.id = ?
	`

	msg := &Message{}
	var editedAt, deletedAt sql.NullTime
	var attachmentsJSON string
	err := s.db.QueryRow(query, id).Scan(
		&msg.ID,
		&msg.ChannelID,
		&msg.AuthorID,
		&msg.AuthorName,
		&msg.AuthorAvatarURL,
		&msg.Content,
		&attachmentsJSON,
		&msg.CreatedAt,
		&editedAt,
		&deletedAt,
	)

	if err == sql.ErrNoRows {
		return nil, ErrMessageNotFound
	}
	if err != nil {
		return nil, err
	}

	_ = json.Unmarshal([]byte(attachmentsJSON), &msg.Attachments)

	if editedAt.Valid {
		msg.EditedAt = &editedAt.Time
	}
	if deletedAt.Valid {
		msg.DeletedAt = &deletedAt.Time
	}

	return msg, nil
}

// ListMessagesByChannel retrieves messages for a channel with pagination
func (s *Store) ListMessagesByChannel(channelID string, beforeID string, limit int) ([]*Message, error) {
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}

	var query string
	var args []interface{}

	if beforeID != "" {
		query = `
			SELECT m.id, m.channel_id, m.author_id, COALESCE(u.display_name, u.username, 'User'), COALESCE(u.avatar_url, ''), m.content, COALESCE(m.attachments, '[]'), m.created_at, m.edited_at, m.deleted_at
			FROM messages m
			LEFT JOIN users u ON m.author_id = u.id
			WHERE m.channel_id = ?
				AND (m.created_at, m.id) < (SELECT created_at, id FROM messages WHERE id = ? AND channel_id = ?)
			ORDER BY m.created_at DESC, m.id DESC
			LIMIT ?
		`
		args = []interface{}{channelID, beforeID, channelID, limit}
	} else {
		query = `
			SELECT m.id, m.channel_id, m.author_id, COALESCE(u.display_name, u.username, 'User'), COALESCE(u.avatar_url, ''), m.content, COALESCE(m.attachments, '[]'), m.created_at, m.edited_at, m.deleted_at
			FROM messages m
			LEFT JOIN users u ON m.author_id = u.id
			WHERE m.channel_id = ?
			ORDER BY m.created_at DESC, m.id DESC
			LIMIT ?
		`
		args = []interface{}{channelID, limit}
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []*Message
	for rows.Next() {
		msg := &Message{}
		var editedAt, deletedAt sql.NullTime
		var attachmentsJSON string
		if err := rows.Scan(
			&msg.ID,
			&msg.ChannelID,
			&msg.AuthorID,
			&msg.AuthorName,
			&msg.AuthorAvatarURL,
			&msg.Content,
			&attachmentsJSON,
			&msg.CreatedAt,
			&editedAt,
			&deletedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(attachmentsJSON), &msg.Attachments)
		if editedAt.Valid {
			msg.EditedAt = &editedAt.Time
		}
		if deletedAt.Valid {
			msg.DeletedAt = &deletedAt.Time
		}
		messages = append(messages, msg)
	}

	return messages, rows.Err()
}

// UpdateMessage updates message content
func (s *Store) UpdateMessage(id, content string) error {
	query := `UPDATE messages SET content = ?, edited_at = ? WHERE id = ?`

	result, err := s.db.Exec(query, content, time.Now(), id)
	if err != nil {
		return err
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrMessageNotFound
	}

	return nil
}

// DeleteMessage soft deletes a message
func (s *Store) DeleteMessage(id string) error {
	query := `UPDATE messages SET deleted_at = ? WHERE id = ?`

	result, err := s.db.Exec(query, time.Now(), id)
	if err != nil {
		return err
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrMessageNotFound
	}

	return nil
}

// SearchMessages searches messages by content
func (s *Store) SearchMessages(query string, limit int) ([]*Message, error) {
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}

	sqlQuery := `
		SELECT id, channel_id, author_id, content, created_at, edited_at, deleted_at
		FROM messages
		WHERE content LIKE ? ESCAPE '\' AND deleted_at IS NULL
		ORDER BY created_at DESC
		LIMIT ?
	`

	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
	rows, err := s.db.Query(sqlQuery, "%"+escaped+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []*Message
	for rows.Next() {
		msg := &Message{}
		var editedAt, deletedAt sql.NullTime
		if err := rows.Scan(
			&msg.ID,
			&msg.ChannelID,
			&msg.AuthorID,
			&msg.Content,
			&msg.CreatedAt,
			&editedAt,
			&deletedAt,
		); err != nil {
			return nil, err
		}
		if editedAt.Valid {
			msg.EditedAt = &editedAt.Time
		}
		if deletedAt.Valid {
			msg.DeletedAt = &deletedAt.Time
		}
		messages = append(messages, msg)
	}

	return messages, rows.Err()
}

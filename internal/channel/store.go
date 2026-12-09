package channel

import (
	"database/sql"
	"errors"
	"time"

	"github.com/abdafwann/peace-parrot/pkg/database"
	"github.com/google/uuid"
)

// ErrChannelNotFound indicates channel doesn't exist
var ErrChannelNotFound = errors.New("channel not found")

// Store handles channel database operations
type Store struct {
	db *database.DB
}

// NewStore creates a new channel store
func NewStore(db *database.DB) *Store {
	return &Store{db: db}
}

// Channel represents a channel in the database
type Channel struct {
	ID        string
	Name      string
	Type      string // "text" or "voice"
	Topic     string
	Position  int
	CreatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateChannel creates a new channel
func (s *Store) CreateChannel(channel *Channel) error {
	if channel.ID == "" {
		channel.ID = uuid.New().String()
	}
	now := time.Now()
	channel.CreatedAt = now
	channel.UpdatedAt = now

	query := `
		INSERT INTO channels (id, name, type, topic, position, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)
	`

	_, err := s.db.Exec(query,
		channel.ID,
		channel.Name,
		channel.Type,
		channel.Topic,
		channel.Position,
		channel.CreatedBy,
		channel.CreatedAt,
		channel.UpdatedAt,
	)
	return err
}

// GetChannelByID retrieves a channel by ID
func (s *Store) GetChannelByID(id string) (*Channel, error) {
	query := `
		SELECT id, name, type, topic, position, COALESCE(created_by, ''), created_at, updated_at
		FROM channels WHERE id = ?
	`

	channel := &Channel{}
	err := s.db.QueryRow(query, id).Scan(
		&channel.ID,
		&channel.Name,
		&channel.Type,
		&channel.Topic,
		&channel.Position,
		&channel.CreatedBy,
		&channel.CreatedAt,
		&channel.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, ErrChannelNotFound
	}
	if err != nil {
		return nil, err
	}

	return channel, nil
}

// ListChannels retrieves all channels ordered by position
func (s *Store) ListChannels() ([]*Channel, error) {
	query := `
		SELECT id, name, type, topic, position, COALESCE(created_by, ''), created_at, updated_at
		FROM channels ORDER BY position ASC
	`

	rows, err := s.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var channels []*Channel
	for rows.Next() {
		channel := &Channel{}
		if err := rows.Scan(
			&channel.ID,
			&channel.Name,
			&channel.Type,
			&channel.Topic,
			&channel.Position,
			&channel.CreatedBy,
			&channel.CreatedAt,
			&channel.UpdatedAt,
		); err != nil {
			return nil, err
		}
		channels = append(channels, channel)
	}

	return channels, rows.Err()
}

// UpdateChannel updates a channel
func (s *Store) UpdateChannel(channel *Channel) error {
	channel.UpdatedAt = time.Now()

	query := `
		UPDATE channels SET name = ?, type = ?, topic = ?, position = ?, updated_at = ?
		WHERE id = ?
	`

	result, err := s.db.Exec(query,
		channel.Name,
		channel.Type,
		channel.Topic,
		channel.Position,
		channel.UpdatedAt,
		channel.ID,
	)
	if err != nil {
		return err
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrChannelNotFound
	}

	return nil
}

// channelMessageChildren lists the tables whose rows point at a channel's
// messages. They are removed before the messages so foreign keys hold.
var channelMessageChildren = []string{
	"reactions",
	"pinned_messages",
	"link_previews",
	"message_requests",
}

// DeleteChannel deletes a channel together with its messages and everything
// attached to them.
func (s *Store) DeleteChannel(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const channelMessages = `SELECT id FROM messages WHERE channel_id = ?`
	for _, table := range channelMessageChildren {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE message_id IN (`+channelMessages+`)`, id); err != nil {
			return err
		}
	}
	// Read markers in other channels never point at these messages, but
	// clear any that do so the delete cannot be blocked.
	if _, err := tx.Exec(`DELETE FROM channel_read_state WHERE channel_id = ? OR last_message_id IN (`+channelMessages+`)`, id, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM messages WHERE channel_id = ?`, id); err != nil {
		return err
	}

	result, err := tx.Exec(`DELETE FROM channels WHERE id = ?`, id)
	if err != nil {
		return err
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrChannelNotFound
	}

	return tx.Commit()
}

// ChannelPositionItem represents an ID and new position pair
type ChannelPositionItem struct {
	ID       string `json:"id"`
	Position int    `json:"position"`
}

// ReorderChannels updates multiple channels' positions atomically
func (s *Store) ReorderChannels(items []ChannelPositionItem) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	query := `UPDATE channels SET position = ?, updated_at = ? WHERE id = ?`
	stmt, err := tx.Prepare(query)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now()
	for _, item := range items {
		if _, err := stmt.Exec(item.Position, now, item.ID); err != nil {
			return err
		}
	}

	return tx.Commit()
}

package upload

import (
	"database/sql"
	"errors"
	"time"

	"github.com/abdafwann/peace-parrot/pkg/database"
)

// ErrNotFound means no upload is recorded for the URL.
var ErrNotFound = errors.New("upload not found")

// File is a stored upload. Metadata comes from the server, never the client.
type File struct {
	ID        string
	OwnerID   string
	URL       string
	Filename  string
	MimeType  string
	Kind      string // "image", "video", "audio", "file"
	Size      int64
	CreatedAt time.Time
}

// Store records uploaded files and who uploaded them.
type Store struct {
	db *database.DB
}

// NewStore creates an upload store.
func NewStore(db *database.DB) *Store {
	return &Store{db: db}
}

// Create records an uploaded file.
func (s *Store) Create(f *File) error {
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`INSERT INTO uploads (id, owner_id, url, filename, mime_type, kind, size, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, f.ID, f.OwnerID, f.URL, f.Filename, f.MimeType, f.Kind, f.Size, f.CreatedAt)
	return err
}

// GetByURL returns the upload stored at a URL.
func (s *Store) GetByURL(url string) (*File, error) {
	f := &File{}
	err := s.db.QueryRow(`SELECT id, owner_id, url, filename, mime_type, kind, size, created_at FROM uploads WHERE url = ?`, url).
		Scan(&f.ID, &f.OwnerID, &f.URL, &f.Filename, &f.MimeType, &f.Kind, &f.Size, &f.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

// OwnedFile returns the upload at url if ownerID uploaded it, or ErrNotFound.
func (s *Store) OwnedFile(ownerID, url string) (*File, error) {
	f, err := s.GetByURL(url)
	if err != nil {
		return nil, err
	}
	if f.OwnerID != ownerID {
		return nil, ErrNotFound
	}
	return f, nil
}

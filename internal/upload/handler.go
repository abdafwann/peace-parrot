package upload

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

const MaxUploadSize = 10 * 1024 * 1024 // 10 MB

// multipartOverhead allows for form boundaries and headers around the file.
const multipartOverhead = 1024 * 1024

type Handler struct {
	uploadDir string
	store     *Store
}

// NewHandler creates an upload handler that stores files under uploadDir and
// records them in store.
func NewHandler(store *Store, uploadDir string) *Handler {
	if uploadDir == "" {
		uploadDir = "uploads"
	}
	_ = os.MkdirAll(uploadDir, 0755)
	return &Handler{uploadDir: uploadDir, store: store}
}

type FileResponse struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	Type     string `json:"type"` // "image", "video", "audio", "file"
	MimeType string `json:"mimeType"`
}

// DetectType determines the MIME type from the file content, falling back to
// the extension only for formats content sniffing cannot recognize.
func DetectType(filename string, data []byte) (mimeType, kind string) {
	mimeType = http.DetectContentType(data)
	if mimeType == "application/octet-stream" {
		switch strings.ToLower(filepath.Ext(filename)) {
		case ".m4a", ".mp3", ".wav", ".ogg", ".mp4", ".webm":
			if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename))); byExt != "" {
				mimeType = byExt
			}
		}
	}
	if base, _, err := mime.ParseMediaType(mimeType); err == nil {
		mimeType = base
	}
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		kind = "image"
	case strings.HasPrefix(mimeType, "video/"):
		kind = "video"
	case strings.HasPrefix(mimeType, "audio/"), mimeType == "application/ogg":
		kind = "audio"
	default:
		kind = "file"
	}
	return mimeType, kind
}

func cleanFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == "/" {
		name = "file"
	}
	for utf8.RuneCountInString(name) > 200 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

func (h *Handler) UploadFile(c echo.Context) error {
	ownerID, _ := c.Get("userId").(string)
	if ownerID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "authentication required"})
	}
	// Reject oversized bodies while reading instead of after buffering them.
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, MaxUploadSize+multipartOverhead)

	fileHeader, err := c.FormFile("file")
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return c.JSON(http.StatusRequestEntityTooLarge, map[string]string{"error": "file size exceeds 10MB limit"})
		}
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "file is required in form-data"})
	}

	if fileHeader.Size > MaxUploadSize {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "file size exceeds 10MB limit"})
	}

	file, err := fileHeader.Open()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read file"})
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, MaxUploadSize+1))
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read file content"})
	}
	if len(data) > MaxUploadSize {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "file size exceeds 10MB limit"})
	}

	originalName := cleanFilename(fileHeader.Filename)
	mimeType, kind := DetectType(originalName, data)

	localURL, err := SaveLocalFile(h.uploadDir, "", originalName, data)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to save file locally"})
	}

	record := &File{
		ID:       uuid.NewString(),
		OwnerID:  ownerID,
		URL:      localURL,
		Filename: originalName,
		MimeType: mimeType,
		Kind:     kind,
		Size:     int64(len(data)),
	}
	if h.store != nil {
		if err := h.store.Create(record); err != nil {
			_ = os.Remove(filepath.Join(h.uploadDir, filepath.Base(localURL)))
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to record upload"})
		}
	}

	return c.JSON(http.StatusOK, FileResponse{
		ID:       record.ID,
		URL:      record.URL,
		Filename: record.Filename,
		Size:     record.Size,
		Type:     record.Kind,
		MimeType: record.MimeType,
	})
}

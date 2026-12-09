package upload

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

func uploadRequest(t *testing.T, h *Handler, userID, filename string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(content)
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/upload", &body)
	req.Header.Set(echo.HeaderContentType, w.FormDataContentType())
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	if userID != "" {
		c.Set("userId", userID)
	}
	if err := h.UploadFile(c); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestUploadTypeComesFromContentNotClaims(t *testing.T) {
	h := NewHandler(nil, t.TempDir())
	rec := uploadRequest(t, h, "user", "innocent.png", []byte("<html><script>alert(1)</script></html>"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var resp FileResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Type != "file" || !strings.HasPrefix(resp.MimeType, "text/html") {
		t.Fatalf("spoofed image accepted as %s (%s)", resp.Type, resp.MimeType)
	}
	if !strings.HasPrefix(resp.URL, "/uploads/") {
		t.Fatalf("unexpected URL %q", resp.URL)
	}
}

func TestUploadRequiresAuthenticatedUser(t *testing.T) {
	h := NewHandler(nil, t.TempDir())
	if rec := uploadRequest(t, h, "", "a.txt", []byte("hi")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestDetectTypeRecognizesCommonMedia(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	wav := append([]byte("RIFF\x00\x00\x00\x00WAVEfmt "), make([]byte, 16)...)
	for _, tc := range []struct {
		name string
		data []byte
		kind string
	}{
		{"a.png", png, "image"},
		{"a.wav", wav, "audio"},
		{"a.txt", []byte("plain text"), "file"},
	} {
		if _, kind := DetectType(tc.name, tc.data); kind != tc.kind {
			t.Errorf("%s: kind = %s, want %s", tc.name, kind, tc.kind)
		}
	}
}

package soundboard

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/upload"
	"github.com/abdafwann/peace-parrot/internal/user"
	"github.com/abdafwann/peace-parrot/internal/websocket"
	"github.com/abdafwann/peace-parrot/pkg/middleware"
	"github.com/labstack/echo/v4"
)

type userStore interface {
	GetUserByID(id string) (*user.User, error)
}

type uploadLookup interface {
	OwnedFile(ownerID, url string) (*upload.File, error)
}

type Handler struct {
	store     *Store
	hub       *websocket.Hub
	userStore userStore
	uploads   uploadLookup
}

// SetUploadLookup lets soundboard items use audio the creator uploaded.
func (h *Handler) SetUploadLookup(uploads uploadLookup) {
	h.uploads = uploads
}

func NewHandler(store *Store, hub *websocket.Hub, userStore userStore) *Handler {
	return &Handler{
		store:     store,
		hub:       hub,
		userStore: userStore,
	}
}

// List handles GET /api/soundboard
func (h *Handler) List(c echo.Context) error {
	items, err := h.store.List()
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list soundboard items", nil)
	}
	return c.JSON(http.StatusOK, items)
}

// Create handles POST /api/soundboard
func (h *Handler) Create(c echo.Context) error {
	userID := auth.GetUserID(c)
	if userID == "" {
		return middleware.WriteError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", nil)
	}

	var req CreateSoundboardItemRequest
	if err := c.Bind(&req); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body", nil)
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Emoji = strings.TrimSpace(req.Emoji)
	req.Duration = strings.TrimSpace(req.Duration)
	req.CustomURL = strings.TrimSpace(req.CustomURL)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 32 {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Name must be 1-32 characters", nil)
	}
	if utf8.RuneCountInString(req.Emoji) > 8 || utf8.RuneCountInString(req.Duration) > 16 {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Emoji or duration is too long", nil)
	}
	if req.CustomURL == "" {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Custom URL is required", nil)
	}
	if h.uploads == nil {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Sound uploads are not available", nil)
	}
	if f, err := h.uploads.OwnedFile(userID, req.CustomURL); err != nil || f.Kind != "audio" {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Sound must be an audio file you uploaded", nil)
	}

	item, err := h.store.Create(&req, &userID)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create soundboard item", nil)
	}

	// Broadcast real-time soundboard item add to all users
	if h.hub != nil {
		h.hub.BroadcastAll("soundboard_item_add", item)
	}

	return c.JSON(http.StatusCreated, item)
}

// Delete handles DELETE /api/soundboard/:id
func (h *Handler) Delete(c echo.Context) error {
	id := c.Param("id")
	if id == "" {
		return middleware.WriteError(c, http.StatusBadRequest, "INVALID_REQUEST", "ID is required", nil)
	}

	item, err := h.store.GetByID(id)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve soundboard item", nil)
	}
	if item == nil {
		return middleware.WriteError(c, http.StatusNotFound, "NOT_FOUND", "Soundboard item not found", nil)
	}

	currentUserID := auth.GetUserID(c)
	isAdmin := false
	if h.userStore != nil && currentUserID != "" {
		if u, err := h.userStore.GetUserByID(currentUserID); err == nil && u != nil {
			isAdmin = strings.EqualFold(u.Role, "Admin")
		}
	}

	isCreator := item.CreatedBy != nil && *item.CreatedBy == currentUserID
	if !isCreator && !isAdmin {
		return middleware.WriteError(c, http.StatusForbidden, "FORBIDDEN", "You do not have permission to delete this soundboard item", nil)
	}

	err = h.store.Delete(id)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to delete soundboard item", nil)
	}

	if h.hub != nil {
		h.hub.BroadcastAll("soundboard_item_delete", map[string]string{
			"id": id,
		})
	}

	return c.JSON(http.StatusOK, map[string]string{
		"message": "Soundboard item deleted successfully",
		"id":      id,
	})
}

package message

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/channel"
	"github.com/abdafwann/peace-parrot/internal/upload"
	"github.com/abdafwann/peace-parrot/internal/user"
	"github.com/abdafwann/peace-parrot/pkg/middleware"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

const timeLayout = "2006-01-02T15:04:05.999999999Z07:00"

// MaxAttachments is the most files one message may carry.
const MaxAttachments = 10

type uploadLookup interface {
	OwnedFile(ownerID, url string) (*upload.File, error)
}

type userStore interface {
	GetUserByID(id string) (*user.User, error)
}

type channelStore interface {
	GetChannelByID(id string) (*channel.Channel, error)
}

// Handler handles message endpoints. HTTP is the only path that creates,
// edits, or deletes messages; each successful change is announced through the
// notifiers so WebSocket clients stay in sync.
type Handler struct {
	store         *Store
	userStore     userStore
	channels      channelStore
	uploads       uploadLookup
	notifyCreated func(*Message, string)
	notifyEdited  func(*Message)
	notifyDeleted func(channelID, messageID string)
}

// SetMessageNotifier configures notifications for newly created messages.
func (h *Handler) SetMessageNotifier(notify func(*Message, string)) {
	h.notifyCreated = notify
}

// SetEditNotifier configures notifications for edited messages.
func (h *Handler) SetEditNotifier(notify func(*Message)) {
	h.notifyEdited = notify
}

// SetDeleteNotifier configures notifications for deleted messages.
func (h *Handler) SetDeleteNotifier(notify func(channelID, messageID string)) {
	h.notifyDeleted = notify
}

// SetChannelChecker makes message creation verify the target text channel.
func (h *Handler) SetChannelChecker(channels channelStore) {
	h.channels = channels
}

// SetUploadLookup lets messages reference files the author uploaded.
func (h *Handler) SetUploadLookup(uploads uploadLookup) {
	h.uploads = uploads
}

// resolveAttachments replaces client-supplied attachment data with the
// server's record of each upload. Only the author's own uploads are accepted.
func (h *Handler) resolveAttachments(ownerID string, requested []Attachment) ([]Attachment, string) {
	if len(requested) == 0 {
		return []Attachment{}, ""
	}
	if len(requested) > MaxAttachments {
		return nil, "A message can have at most 10 attachments"
	}
	if h.uploads == nil {
		return nil, "Attachments are not available"
	}
	resolved := make([]Attachment, 0, len(requested))
	seen := make(map[string]bool, len(requested))
	for _, a := range requested {
		f, err := h.uploads.OwnedFile(ownerID, a.URL)
		if err != nil {
			return nil, "Attachment not found"
		}
		if seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		resolved = append(resolved, Attachment{ID: f.ID, URL: f.URL, Filename: f.Filename, Size: f.Size, Type: f.Kind, MimeType: f.MimeType})
	}
	return resolved, ""
}

// NewHandler creates a new message handler
func NewHandler(store *Store, userStore userStore) *Handler {
	return &Handler{store: store, userStore: userStore}
}

// MessageRequest represents message create/edit request
type MessageRequest struct {
	Content     string       `json:"content"`
	Attachments []Attachment `json:"attachments,omitempty"`
	RequestID   string       `json:"requestId,omitempty"`
}

// MessageResponse represents message in API response
type MessageResponse struct {
	ID              string            `json:"id"`
	RequestID       string            `json:"requestId,omitempty"`
	ChannelID       string            `json:"channel_id"`
	AuthorID        string            `json:"author_id"`
	AuthorName      string            `json:"author_name,omitempty"`
	AuthorAvatarURL string            `json:"author_avatar_url,omitempty"`
	Content         string            `json:"content"`
	Attachments     []Attachment      `json:"attachments"`
	Reactions       []ReactionSummary `json:"reactions,omitempty"`
	CreatedAt       string            `json:"created_at"`
	EditedAt        *string           `json:"edited_at,omitempty"`
	DeletedAt       *string           `json:"deleted_at,omitempty"`
}

func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

// toResponse converts a stored message. Deleted messages keep their identity
// and timestamps but never expose their former content or attachments.
func toResponse(msg *Message) MessageResponse {
	resp := MessageResponse{
		ID:              msg.ID,
		ChannelID:       msg.ChannelID,
		AuthorID:        msg.AuthorID,
		AuthorName:      msg.AuthorName,
		AuthorAvatarURL: msg.AuthorAvatarURL,
		Content:         msg.Content,
		Attachments:     msg.Attachments,
		CreatedAt:       formatTime(msg.CreatedAt),
	}
	if resp.Attachments == nil {
		resp.Attachments = []Attachment{}
	}
	if msg.EditedAt != nil {
		edited := formatTime(*msg.EditedAt)
		resp.EditedAt = &edited
	}
	if msg.DeletedAt != nil {
		deleted := formatTime(*msg.DeletedAt)
		resp.DeletedAt = &deleted
		resp.Content = ""
		resp.Attachments = []Attachment{}
	}
	return resp
}

func validateContent(content string) (string, string) {
	content = trimAndValidate(content)
	if utf8.RuneCountInString(content) > MaxMessageLength {
		return "", "Message exceeds maximum length of 4000 characters"
	}
	return content, ""
}

func (h *Handler) isAdmin(userID string) bool {
	if h.userStore == nil || userID == "" {
		return false
	}
	u, err := h.userStore.GetUserByID(userID)
	return err == nil && u != nil && strings.EqualFold(u.Role, "Admin")
}

// List handles GET /api/channels/:id/messages
func (h *Handler) List(c echo.Context) error {
	channelID := c.Param("id")
	beforeID := c.QueryParam("before")
	limit := DefaultPageSize

	// Parse limit if provided
	if l := c.QueryParam("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	messages, err := h.store.ListMessagesByChannel(channelID, beforeID, limit)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list messages", nil)
	}
	messageIDs := make([]string, 0, len(messages))
	for _, msg := range messages {
		if msg.DeletedAt == nil {
			messageIDs = append(messageIDs, msg.ID)
		}
	}
	reactions, err := h.store.GetReactionSummaries(messageIDs, auth.GetUserID(c))
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list reactions", nil)
	}

	response := make([]MessageResponse, len(messages))
	for i, msg := range messages {
		response[i] = toResponse(msg)
		response[i].Reactions = reactions[msg.ID]
	}

	return c.JSON(http.StatusOK, response)
}

// Create handles POST /api/channels/:id/messages
func (h *Handler) Create(c echo.Context) error {
	channelID := c.Param("id")
	authorID := auth.GetUserID(c)
	if authorID == "" {
		return middleware.WriteError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", nil)
	}

	var req MessageRequest
	if err := c.Bind(&req); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid request body", nil)
	}

	content, problem := validateContent(req.Content)
	if problem != "" {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", problem, nil)
	}
	if content == "" && len(req.Attachments) == 0 {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Message content or attachment is required", nil)
	}

	if h.channels != nil {
		ch, err := h.channels.GetChannelByID(channelID)
		if errors.Is(err, channel.ErrChannelNotFound) {
			return middleware.WriteError(c, http.StatusNotFound, "CHANNEL_NOT_FOUND", "Channel not found", nil)
		}
		if err != nil {
			return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to read channel", nil)
		}
		if ch.Type != "text" {
			return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Messages can only be sent to text channels", nil)
		}
	}

	attachments, problem := h.resolveAttachments(authorID, req.Attachments)
	if problem != "" {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", problem, nil)
	}

	msg := &Message{
		ChannelID:   channelID,
		AuthorID:    authorID,
		Content:     content,
		Attachments: attachments,
	}

	created := true
	if req.RequestID != "" {
		if _, err := uuid.Parse(req.RequestID); err != nil || len(req.RequestID) != 36 {
			return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid request ID", nil)
		}
		var err error
		msg, created, err = h.store.CreateIdempotent(msg, req.RequestID)
		if errors.Is(err, ErrMessageRequestConflict) {
			return middleware.WriteError(c, http.StatusConflict, "REQUEST_CONFLICT", "Request ID already used", nil)
		}
		if err != nil {
			return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create message", nil)
		}
	} else {
		if err := h.store.CreateMessage(msg); err != nil {
			return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create message", nil)
		}
		if saved, err := h.store.GetMessageByID(msg.ID); err == nil && saved != nil {
			msg = saved
		}
	}
	if created && h.notifyCreated != nil {
		h.notifyCreated(msg, req.RequestID)
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	resp := toResponse(msg)
	resp.RequestID = req.RequestID
	return c.JSON(status, resp)
}

// Update handles PATCH /api/messages/:id. Only the author may edit a message.
func (h *Handler) Update(c echo.Context) error {
	id := c.Param("id")

	var req MessageRequest
	if err := c.Bind(&req); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid request body", nil)
	}

	content, problem := validateContent(req.Content)
	if problem != "" {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", problem, nil)
	}
	if content == "" {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Message content is required", nil)
	}

	existingMsg, err := h.store.GetMessageByID(id)
	if err != nil {
		if errors.Is(err, ErrMessageNotFound) {
			return middleware.WriteError(c, http.StatusNotFound, "MESSAGE_NOT_FOUND", "Message not found", nil)
		}
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve message", nil)
	}
	if existingMsg.DeletedAt != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Cannot edit a deleted message", nil)
	}
	if existingMsg.AuthorID != auth.GetUserID(c) {
		return middleware.WriteError(c, http.StatusForbidden, "FORBIDDEN", "You can only edit your own messages", nil)
	}

	if err := h.store.UpdateMessage(id, content); err != nil {
		if errors.Is(err, ErrMessageNotFound) {
			return middleware.WriteError(c, http.StatusNotFound, "MESSAGE_NOT_FOUND", "Message not found", nil)
		}
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update message", nil)
	}

	msg, err := h.store.GetMessageByID(id)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to get message", nil)
	}
	if h.notifyEdited != nil {
		h.notifyEdited(msg)
	}
	return c.JSON(http.StatusOK, toResponse(msg))
}

// Delete handles DELETE /api/messages/:id. The author or an admin may delete.
func (h *Handler) Delete(c echo.Context) error {
	id := c.Param("id")

	existingMsg, err := h.store.GetMessageByID(id)
	if err != nil {
		if errors.Is(err, ErrMessageNotFound) {
			return middleware.WriteError(c, http.StatusNotFound, "MESSAGE_NOT_FOUND", "Message not found", nil)
		}
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve message", nil)
	}

	currentUserID := auth.GetUserID(c)
	if existingMsg.AuthorID != currentUserID && !h.isAdmin(currentUserID) {
		return middleware.WriteError(c, http.StatusForbidden, "FORBIDDEN", "You do not have permission to delete this message", nil)
	}
	if existingMsg.DeletedAt != nil {
		return c.NoContent(http.StatusNoContent)
	}

	if err := h.store.DeleteMessage(id); err != nil {
		if errors.Is(err, ErrMessageNotFound) {
			return middleware.WriteError(c, http.StatusNotFound, "MESSAGE_NOT_FOUND", "Message not found", nil)
		}
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to delete message", nil)
	}
	if h.notifyDeleted != nil {
		h.notifyDeleted(existingMsg.ChannelID, existingMsg.ID)
	}

	return c.NoContent(http.StatusNoContent)
}

// Search handles GET /api/messages/search
func (h *Handler) Search(c echo.Context) error {
	query := strings.TrimSpace(c.QueryParam("q"))
	if query == "" {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Search query is required", nil)
	}

	messages, err := h.store.SearchMessages(query, DefaultPageSize)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to search messages", nil)
	}

	response := make([]MessageResponse, len(messages))
	for i, msg := range messages {
		response[i] = toResponse(msg)
	}

	return c.JSON(http.StatusOK, response)
}

// trimAndValidate trims surrounding whitespace while preserving UTF-8 content.
func trimAndValidate(content string) string {
	return strings.Trim(content, " \t\n\r")
}

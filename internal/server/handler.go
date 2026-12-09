package server

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/moderation"
	"github.com/abdafwann/peace-parrot/internal/upload"
	"github.com/abdafwann/peace-parrot/internal/user"
	"github.com/abdafwann/peace-parrot/internal/websocket"
	"github.com/labstack/echo/v4"
)

// Handler handles server settings and admin moderation requests
type Handler struct {
	serverStore *Store
	userStore   *user.Store
	modStore    *moderation.Store
	hub         *websocket.Hub
	voiceMute   func(string, bool)
	revokeUser  func(string) error
}

func (h *Handler) SetVoiceMuteNotifier(notify func(string, bool)) { h.voiceMute = notify }

// SetSessionRevoker ends a user's login sessions when they are banned.
func (h *Handler) SetSessionRevoker(revoke func(userID string) error) { h.revokeUser = revoke }

// NewHandler creates a new server handler
func NewHandler(
	serverStore *Store,
	userStore *user.Store,
	modStore *moderation.Store,
	hub *websocket.Hub,
) *Handler {
	return &Handler{
		serverStore: serverStore,
		userStore:   userStore,
		modStore:    modStore,
		hub:         hub,
	}
}

// UpdateServerSettingsRequest represents body for server settings update
type UpdateServerSettingsRequest struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	SlowModeSeconds int    `json:"slowModeSeconds"`
}

// UpdateMemberRoleRequest represents role update payload
type UpdateMemberRoleRequest struct {
	Role string `json:"role"` // "Admin", "Moderator", "Member"
}

// MuteMemberRequest represents mute payload
type MuteMemberRequest struct {
	DurationMinutes int `json:"durationMinutes"`
}

// GetServerSettings returns global server settings
func (h *Handler) GetServerSettings(c echo.Context) error {
	settings, err := h.serverStore.GetServerSettings()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to get server settings"})
	}
	return c.JSON(http.StatusOK, settings)
}

// UpdateServerSettings updates server details
func (h *Handler) UpdateServerSettings(c echo.Context) error {
	var req UpdateServerSettingsRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "server name is required"})
	}
	if len(req.Name) > 100 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "server name must not exceed 100 characters"})
	}
	req.Description = strings.TrimSpace(req.Description)
	if len(req.Description) > 2000 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "description must not exceed 2000 characters"})
	}

	if err := h.serverStore.UpdateServerSettings(req.Name, req.Description, req.SlowModeSeconds); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update server settings"})
	}

	settings, _ := h.serverStore.GetServerSettings()

	// Broadcast server update event to all connected clients
	if h.hub != nil {
		h.hub.BroadcastAll("server_settings_updated", settings)
	}

	return c.JSON(http.StatusOK, settings)
}

const maxIconSize = 10 * 1024 * 1024

// isIconImage reports whether data is a JPG, PNG, WEBP or GIF by content.
func isIconImage(filename string, data []byte) bool {
	if len(data) > maxIconSize {
		return false
	}
	mimeType, _ := upload.DetectType(filename, data)
	switch mimeType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return true
	}
	return false
}

// UploadServerIcon handles uploading a new server icon
func (h *Handler) UploadServerIcon(c echo.Context) error {
	fileHeader, err := c.FormFile("icon")
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "missing icon file in form data"})
	}

	if fileHeader.Size > maxIconSize {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "file too large (max 10MB)"})
	}

	file, err := fileHeader.Open()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to open uploaded file"})
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxIconSize+1))
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read file"})
	}
	if !isIconImage(fileHeader.Filename, data) {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "unsupported file format. Use JPG, PNG, WEBP, or GIF"})
	}

	iconURL, err := upload.SaveLocalFile("uploads", "server", fileHeader.Filename, data)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to save server icon"})
	}

	_, err = h.serverStore.UpdateServerIcon(iconURL, "")
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update server icon"})
	}

	settings, _ := h.serverStore.GetServerSettings()
	if h.hub != nil {
		h.hub.BroadcastAll("server_settings_updated", settings)
	}

	return c.JSON(http.StatusOK, settings)
}

// ListBans returns all bans
func (h *Handler) ListBans(c echo.Context) error {
	bans, err := h.serverStore.ListBans()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to list bans"})
	}
	return c.JSON(http.StatusOK, bans)
}

// ownerID returns the server owner's user ID, or "" when unknown.
func (h *Handler) ownerID() string {
	if h.serverStore == nil {
		return ""
	}
	ownerID, err := h.serverStore.ResolveOwnerID()
	if err != nil {
		return ""
	}
	return ownerID
}

// moderationTarget validates the user an admin action applies to. It rejects
// acting on oneself and on the server owner, and reports unknown users.
func (h *Handler) moderationTarget(c echo.Context) (string, string, bool, error) {
	targetUserID := c.Param("userId")
	actorID := auth.GetUserID(c)
	if targetUserID == actorID {
		return "", "", false, c.JSON(http.StatusBadRequest, map[string]string{"error": "you cannot apply this action to yourself"})
	}
	if _, err := h.userStore.GetUserByID(targetUserID); err != nil {
		if errors.Is(err, user.ErrUserNotFound) {
			return "", "", false, c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}
		return "", "", false, c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read user"})
	}
	if h.ownerID() == targetUserID {
		return "", "", false, c.JSON(http.StatusForbidden, map[string]string{"error": "the server owner cannot be moderated"})
	}
	return targetUserID, actorID, true, nil
}

// BanUser bans a user and closes their active connections.
func (h *Handler) BanUser(c echo.Context) error {
	targetUserID, actorID, ok, resp := h.moderationTarget(c)
	if !ok {
		return resp
	}
	if err := h.modStore.BanUser(targetUserID, actorID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to ban user"})
	}
	if h.revokeUser != nil {
		if err := h.revokeUser(targetUserID); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "user banned but sessions were not ended"})
		}
	}
	if h.hub != nil {
		h.hub.DisconnectUser(targetUserID, "account banned")
		h.hub.BroadcastAll("user_banned", map[string]string{"userId": targetUserID})
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "user banned successfully"})
}

// UnbanUser unbans a user
func (h *Handler) UnbanUser(c echo.Context) error {
	targetUserID := c.Param("userId")
	if err := h.modStore.UnbanUser(targetUserID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to unban user"})
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "user unbanned successfully"})
}

// KickUser records a kick, tells the user's clients why, and closes their
// connections from the server side. The user may log in again.
func (h *Handler) KickUser(c echo.Context) error {
	targetUserID, actorID, ok, resp := h.moderationTarget(c)
	if !ok {
		return resp
	}
	if err := h.modStore.KickUser(targetUserID, actorID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to kick user"})
	}
	if h.hub != nil {
		h.hub.SendAndDisconnectUser(targetUserID, "force_disconnect", map[string]string{"reason": "You have been kicked from the server."}, "kicked")
		h.hub.BroadcastAll("user_kicked", map[string]string{"userId": targetUserID})
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "user kicked successfully"})
}

// MuteUser applies a permanent voice mute.
func (h *Handler) MuteUser(c echo.Context) error {
	targetUserID, actorID, ok, resp := h.moderationTarget(c)
	if !ok {
		return resp
	}
	if err := h.modStore.MuteUser(targetUserID, actorID, 0); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to mute user"})
	}
	if h.voiceMute != nil {
		h.voiceMute(targetUserID, true)
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "user muted successfully"})
}

// UnmuteUser unmutes a user
func (h *Handler) UnmuteUser(c echo.Context) error {
	targetUserID := c.Param("userId")
	if err := h.modStore.UnmuteUser(targetUserID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to unmute user"})
	}
	if h.voiceMute != nil {
		h.voiceMute(targetUserID, false)
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "user unmuted successfully"})
}

// UpdateMemberRole assigns one of the server's roles to a user. The owner's
// role cannot change and the last admin cannot be demoted.
func (h *Handler) UpdateMemberRole(c echo.Context) error {
	targetUserID := c.Param("userId")
	var req UpdateMemberRoleRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	req.Role = strings.TrimSpace(req.Role)
	if req.Role == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "role name cannot be empty"})
	}

	roles, err := h.serverStore.ListRoles()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read roles"})
	}
	role := ""
	for _, r := range roles {
		if strings.EqualFold(r.Name, req.Role) {
			role = r.Name
			break
		}
	}
	if role == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "unknown role"})
	}

	target, err := h.userStore.GetUserByID(targetUserID)
	if err != nil {
		if errors.Is(err, user.ErrUserNotFound) {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read user"})
	}
	if h.ownerID() == targetUserID && !strings.EqualFold(role, target.Role) {
		return c.JSON(http.StatusForbidden, map[string]string{"error": "the server owner's role cannot be changed"})
	}
	if strings.EqualFold(target.Role, "Admin") && !strings.EqualFold(role, "Admin") {
		admins, err := h.userStore.CountAdmins()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to count admins"})
		}
		if admins <= 1 {
			return c.JSON(http.StatusConflict, map[string]string{"error": "the last admin cannot be demoted"})
		}
	}

	if err := h.userStore.UpdateUserRole(targetUserID, role); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update user role"})
	}

	if h.hub != nil {
		h.hub.BroadcastAll("user_role_updated", map[string]interface{}{
			"userId": targetUserID,
			"role":   role,
		})
	}

	return c.JSON(http.StatusOK, map[string]string{"message": "user role updated successfully", "role": role})
}

// CreateRoleRequest payload. Permissions are accepted for compatibility but
// ignored: only the built-in Admin role grants authority, every other role is
// a cosmetic badge.
type CreateRoleRequest struct {
	Name        string `json:"name"`
	Color       string `json:"color"`
	IconURL     string `json:"iconUrl"`
	Permissions int    `json:"permissions"`
}

// builtinRoles are the roles that carry meaning on the server. They cannot be
// renamed or deleted, and no other role may reuse their names.
var builtinRoles = map[string]string{"role-admin": "Admin", "role-member": "Member"}

const maxRoleNameLength = 32

var roleColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// checkRole validates a role payload against the existing roles. It returns
// the current role when roleID is set.
func (h *Handler) checkRole(roleID string, req *CreateRoleRequest) (*Role, int, string) {
	req.Name = strings.TrimSpace(req.Name)
	req.IconURL = strings.TrimSpace(req.IconURL)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > maxRoleNameLength {
		return nil, http.StatusBadRequest, "role name must be 1-32 characters"
	}
	if req.Color == "" {
		req.Color = "#99AAB5"
	}
	if !roleColor.MatchString(req.Color) {
		return nil, http.StatusBadRequest, "role color must be a #RRGGBB value"
	}
	if utf8.RuneCountInString(req.IconURL) > 8 && !strings.HasPrefix(req.IconURL, "/uploads/") {
		return nil, http.StatusBadRequest, "role icon must be an emoji or an uploaded icon"
	}
	roles, err := h.serverStore.ListRoles()
	if err != nil {
		return nil, http.StatusInternalServerError, "failed to read roles"
	}
	var current *Role
	for i := range roles {
		if roles[i].ID == roleID {
			current = roles[i]
		}
	}
	if roleID != "" && current == nil {
		return nil, http.StatusNotFound, "role not found"
	}
	if fixed, ok := builtinRoles[roleID]; ok {
		req.Name = fixed
	}
	for _, r := range roles {
		if r.ID != roleID && strings.EqualFold(r.Name, req.Name) {
			return nil, http.StatusConflict, "a role with that name already exists"
		}
	}
	for id, name := range builtinRoles {
		if id != roleID && strings.EqualFold(name, req.Name) {
			return nil, http.StatusConflict, "that role name is reserved"
		}
	}
	return current, 0, ""
}

// ListRoles returns all server roles
func (h *Handler) ListRoles(c echo.Context) error {
	roles, err := h.serverStore.ListRoles()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to list roles"})
	}
	return c.JSON(http.StatusOK, roles)
}

// CreateRole creates a new cosmetic role.
func (h *Handler) CreateRole(c echo.Context) error {
	var req CreateRoleRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	if _, status, msg := h.checkRole("", &req); status != 0 {
		return c.JSON(status, map[string]string{"error": msg})
	}

	role, err := h.serverStore.CreateRole(req.Name, req.Color, req.IconURL, 0)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create role"})
	}

	if h.hub != nil {
		h.hub.BroadcastAll("role_created", role)
	}

	return c.JSON(http.StatusCreated, role)
}

// UpdateRole updates a role's name, color and icon. Members holding a renamed
// role keep it under the new name.
func (h *Handler) UpdateRole(c echo.Context) error {
	roleID := c.Param("id")
	var req CreateRoleRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	current, status, msg := h.checkRole(roleID, &req)
	if status != 0 {
		return c.JSON(status, map[string]string{"error": msg})
	}

	role, err := h.serverStore.UpdateRole(roleID, req.Name, req.Color, req.IconURL, current.Permissions)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update role"})
	}
	if current.Name != role.Name {
		if err := h.reassignMembers(current.Name, role.Name); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update members with this role"})
		}
	}

	if h.hub != nil {
		h.hub.BroadcastAll("role_updated", role)
	}

	return c.JSON(http.StatusOK, role)
}

// reassignMembers moves members from one role name to another and tells
// clients about each change.
func (h *Handler) reassignMembers(from, to string) error {
	ids, err := h.userStore.ReassignRole(from, to)
	if err != nil {
		return err
	}
	if h.hub != nil {
		for _, id := range ids {
			h.hub.BroadcastAll("user_role_updated", map[string]interface{}{"userId": id, "role": to})
		}
	}
	return nil
}

// UploadRoleIcon handles POST /api/server/roles/:id/icon (Admin only)
func (h *Handler) UploadRoleIcon(c echo.Context) error {
	roleID := c.Param("id")
	fileHeader, err := c.FormFile("icon")
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "icon file is required"})
	}

	if fileHeader.Size > maxIconSize {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "file size must not exceed 10MB"})
	}

	file, err := fileHeader.Open()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to open uploaded file"})
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxIconSize+1))
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read file data"})
	}
	if !isIconImage(fileHeader.Filename, data) {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "unsupported file format"})
	}

	iconURL, err := upload.SaveLocalFile("uploads", "roles", fileHeader.Filename, data)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to save role icon"})
	}

	_, err = h.serverStore.UpdateRoleIcon(roleID, iconURL, "")
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update role icon in database"})
	}

	if h.hub != nil {
		h.hub.BroadcastAll("role_updated", map[string]interface{}{
			"id":      roleID,
			"iconUrl": iconURL,
		})
	}

	return c.JSON(http.StatusOK, map[string]string{
		"message": "role icon uploaded successfully",
		"iconUrl": iconURL,
	})
}

// DeleteRole deletes a custom role; its members fall back to Member.
func (h *Handler) DeleteRole(c echo.Context) error {
	roleID := c.Param("id")
	if _, ok := builtinRoles[roleID]; ok {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "built-in roles cannot be deleted"})
	}
	roles, err := h.serverStore.ListRoles()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read roles"})
	}
	name := ""
	for _, r := range roles {
		if r.ID == roleID {
			name = r.Name
		}
	}
	if name == "" {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "role not found"})
	}
	if err := h.serverStore.DeleteRole(roleID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to delete role"})
	}
	if err := h.reassignMembers(name, builtinRoles["role-member"]); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update members with this role"})
	}

	if h.hub != nil {
		h.hub.BroadcastAll("role_deleted", map[string]string{"id": roleID})
	}

	return c.JSON(http.StatusOK, map[string]string{"message": "role deleted successfully"})
}

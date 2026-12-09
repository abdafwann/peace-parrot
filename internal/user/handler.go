package user

import (
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/abdafwann/peace-parrot/internal/upload"
	"github.com/abdafwann/peace-parrot/pkg/middleware"
	"github.com/labstack/echo/v4"
)

const (
	MaxDisplayNameLength = 32
	MaxBioLength         = 190
)

// profileGradient matches the preset CSS gradients the client offers.
var profileGradient = regexp.MustCompile(`^linear-gradient\(\d{1,3}deg(, #[0-9a-fA-F]{3,8}){2,4}\)$`)

type uploadLookup interface {
	OwnedFile(ownerID, url string) (*upload.File, error)
}

// UserResponse represents public user information
type UserResponse struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
	BannerURL   string `json:"bannerUrl,omitempty"`
	Bio         string `json:"bio,omitempty"`
	Role        string `json:"role,omitempty"`
}

// Handler handles user HTTP requests
type Handler struct {
	store               *Store
	uploads             uploadLookup
	notifyProfileUpdate func(UserResponse)
	notifyBlocksUpdate  func(string)
}

func (h *Handler) SetProfileUpdateNotifier(notify func(UserResponse)) {
	h.notifyProfileUpdate = notify
}

func profileResponse(u *User) UserResponse {
	displayName := u.DisplayName
	if displayName == "" {
		displayName = u.Username
	}
	role := u.Role
	if role == "" {
		role = "Member"
	}
	return UserResponse{ID: u.ID, Username: u.Username, DisplayName: displayName, AvatarURL: u.AvatarURL, BannerURL: u.BannerURL, Bio: u.Bio, Role: role}
}

func (h *Handler) respondWithUpdatedProfile(c echo.Context, u *User) error {
	profile := profileResponse(u)
	if h.notifyProfileUpdate != nil {
		h.notifyProfileUpdate(profile)
	}
	return c.JSON(http.StatusOK, profile)
}

// NewHandler creates a new user handler
func NewHandler(store *Store) *Handler {
	return &Handler{store: store}
}

// SetUploadLookup lets profiles use images the user uploaded.
func (h *Handler) SetUploadLookup(uploads uploadLookup) {
	h.uploads = uploads
}

// validImage reports whether a profile image value is acceptable: unchanged,
// cleared, a preset gradient, or an image the user uploaded.
func (h *Handler) validImage(userID, current, value string) bool {
	if value == current || value == "" || profileGradient.MatchString(value) {
		return true
	}
	if h.uploads == nil {
		return false
	}
	f, err := h.uploads.OwnedFile(userID, value)
	return err == nil && f.Kind == "image"
}

// List handles GET /api/users
func (h *Handler) List(c echo.Context) error {
	users, err := h.store.ListUsers()
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list users", nil)
	}

	response := make([]UserResponse, len(users))
	for i, u := range users {
		role := u.Role
		if role == "" {
			role = "Member"
		}

		response[i] = UserResponse{
			ID:          u.ID,
			Username:    u.Username,
			DisplayName: u.DisplayName,
			AvatarURL:   u.AvatarURL,
			BannerURL:   u.BannerURL,
			Bio:         u.Bio,
			Role:        role,
		}
	}

	return c.JSON(http.StatusOK, response)
}

// UpdateProfileRequest for PATCH /api/users/me
type UpdateProfileRequest struct {
	DisplayName *string `json:"displayName"`
	AvatarURL   *string `json:"avatarUrl"`
	BannerURL   *string `json:"bannerUrl"`
	Bio         *string `json:"bio"`
}

// GetMe handles GET /api/users/me
func (h *Handler) GetMe(c echo.Context) error {
	userID, ok := c.Get("userId").(string)
	if !ok || userID == "" {
		return middleware.WriteError(c, http.StatusUnauthorized, "UNAUTHORIZED", "User not authenticated", nil)
	}

	u, err := h.store.GetUserByID(userID)
	if err != nil {
		return middleware.WriteError(c, http.StatusNotFound, "USER_NOT_FOUND", "User not found", nil)
	}

	displayName := u.DisplayName
	if displayName == "" {
		displayName = u.Username
	}

	role := u.Role
	if role == "" {
		role = "Member"
	}

	return c.JSON(http.StatusOK, UserResponse{
		ID:          u.ID,
		Username:    u.Username,
		DisplayName: displayName,
		AvatarURL:   u.AvatarURL,
		BannerURL:   u.BannerURL,
		Bio:         u.Bio,
		Role:        role,
	})
}

// UpdateMe handles PATCH /api/users/me
func (h *Handler) UpdateMe(c echo.Context) error {
	userID, ok := c.Get("userId").(string)
	if !ok || userID == "" {
		return middleware.WriteError(c, http.StatusUnauthorized, "UNAUTHORIZED", "User not authenticated", nil)
	}

	var req UpdateProfileRequest
	if err := c.Bind(&req); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid request body", nil)
	}

	u, err := h.store.GetUserByID(userID)
	if err != nil {
		return middleware.WriteError(c, http.StatusNotFound, "USER_NOT_FOUND", "User not found", nil)
	}

	if req.DisplayName != nil {
		name := strings.TrimSpace(*req.DisplayName)
		if utf8.RuneCountInString(name) > MaxDisplayNameLength {
			return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Display name must be at most 32 characters", nil)
		}
		u.DisplayName = name
	}
	if req.Bio != nil {
		bio := strings.TrimSpace(*req.Bio)
		if utf8.RuneCountInString(bio) > MaxBioLength {
			return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Bio must be at most 190 characters", nil)
		}
		u.Bio = bio
	}
	if req.AvatarURL != nil {
		value := strings.TrimSpace(*req.AvatarURL)
		if !h.validImage(userID, u.AvatarURL, value) {
			return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Avatar must be an image you uploaded", nil)
		}
		u.AvatarURL = value
	}
	if req.BannerURL != nil {
		value := strings.TrimSpace(*req.BannerURL)
		if !h.validImage(userID, u.BannerURL, value) {
			return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Banner must be an image you uploaded", nil)
		}
		u.BannerURL = value
	}

	if err := h.store.UpdateUser(u); err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update profile", nil)
	}

	return h.respondWithUpdatedProfile(c, u)
}

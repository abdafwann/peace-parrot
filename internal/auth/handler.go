package auth

import (
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/abdafwann/peace-parrot/internal/invite"
	"github.com/abdafwann/peace-parrot/internal/user"
	"github.com/abdafwann/peace-parrot/pkg/middleware"
	"github.com/labstack/echo/v4"
	"golang.org/x/crypto/bcrypt"
)

// AuthHandler handles authentication endpoints
type AuthHandler struct {
	userStore   *user.Store
	inviteStore *invite.Store
	sessions    *SessionManager
	sockets     SocketCloser
	bans        BanChecker
	rateLimit   *RateLimiter
	setupToken  string
}

// LoginRequest represents login request body
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// RegisterRequest represents registration request body
type RegisterRequest struct {
	InviteCode  string `json:"invite_code"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name,omitempty"`
}

// AuthResponse represents auth success response
type AuthResponse struct {
	Token string    `json:"token"`
	User  user.User `json:"user"`
}

// NewAuthHandler creates a new auth handler
func NewAuthHandler(store *user.Store, inviteStore *invite.Store, sessions *SessionManager, bans BanChecker) *AuthHandler {
	return &AuthHandler{
		userStore:   store,
		inviteStore: inviteStore,
		sessions:    sessions,
		bans:        bans,
		rateLimit:   NewRateLimiter(DefaultRateLimit, DefaultRateWindow),
	}
}

// SocketCloser closes live WebSocket connections when sessions end.
type SocketCloser interface {
	DisconnectUser(userID, reason string)
	DisconnectSession(sessionID, reason string)
	DisconnectUserExceptSession(userID, keepSessionID, reason string)
}

// SetSocketCloser lets logout close the WebSocket connections it revokes.
func (h *AuthHandler) SetSocketCloser(sockets SocketCloser) {
	h.sockets = sockets
}

// Logout handles POST /api/auth/logout and ends the caller's session.
func (h *AuthHandler) Logout(c echo.Context) error {
	claims := GetClaims(c)
	if claims == nil {
		return middleware.WriteError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", nil)
	}
	if err := h.sessions.RevokeSession(claims.SessionID); err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to end session", nil)
	}
	if h.sockets != nil {
		h.sockets.DisconnectSession(claims.SessionID, "logged out")
	}
	return c.NoContent(http.StatusNoContent)
}

// LogoutAll handles POST /api/auth/logout-all and ends every session of the
// caller, on every device.
func (h *AuthHandler) LogoutAll(c echo.Context) error {
	claims := GetClaims(c)
	if claims == nil {
		return middleware.WriteError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", nil)
	}
	if err := h.sessions.RevokeUser(claims.UserID); err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to end sessions", nil)
	}
	if h.sockets != nil {
		h.sockets.DisconnectUser(claims.UserID, "logged out")
	}
	return c.NoContent(http.StatusNoContent)
}

// ChangePasswordRequest is the body of POST /api/auth/password.
type ChangePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// ChangePassword handles POST /api/auth/password. It requires the current
// password and ends every other session of the user, keeping this one.
func (h *AuthHandler) ChangePassword(c echo.Context) error {
	claims := GetClaims(c)
	if claims == nil {
		return middleware.WriteError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", nil)
	}
	var req ChangePasswordRequest
	if err := c.Bind(&req); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid request body", nil)
	}
	req.CurrentPassword = strings.TrimSpace(req.CurrentPassword)
	req.NewPassword = strings.TrimSpace(req.NewPassword)
	if !h.rateLimit.Allow("password:" + claims.UserID) {
		return middleware.WriteError(c, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Too many attempts. Please wait.", nil)
	}
	u, err := h.userStore.GetUserByID(claims.UserID)
	if err != nil {
		return middleware.WriteError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Account not found", nil)
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.CurrentPassword)) != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "INVALID_CREDENTIALS", "Current password is incorrect", nil)
	}
	if err := ValidatePassword(req.NewPassword); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "PASSWORD_TOO_WEAK", err.Error(), nil)
	}
	if req.NewPassword == req.CurrentPassword {
		return middleware.WriteError(c, http.StatusBadRequest, "PASSWORD_UNCHANGED", "New password must be different", nil)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), 12)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process password", nil)
	}
	if err := h.userStore.UpdatePassword(u.ID, string(hash)); err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update password", nil)
	}
	if err := h.sessions.RevokeUserExcept(u.ID, claims.SessionID); err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Password changed, but other sessions could not be ended", nil)
	}
	if h.sockets != nil {
		h.sockets.DisconnectUserExceptSession(u.ID, claims.SessionID, "password changed")
	}
	return c.NoContent(http.StatusNoContent)
}

// Login handles POST /api/auth/login
func (h *AuthHandler) Login(c echo.Context) error {
	var req LoginRequest
	if err := c.Bind(&req); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid request body", nil)
	}

	// Validate input
	req.Username = strings.TrimSpace(strings.ToLower(req.Username))
	req.Password = strings.TrimSpace(req.Password)

	if req.Username == "" || req.Password == "" {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Username and password are required", nil)
	}

	// Check rate limit
	clientIP := c.RealIP()
	if !h.rateLimit.Allow(clientIP) {
		return middleware.WriteError(c, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Too many login attempts. Please wait.", nil)
	}

	// Find user
	u, err := h.userStore.GetUserByUsername(req.Username)
	if err != nil {
		return middleware.WriteError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid username or password", nil)
	}

	// Verify password
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)); err != nil {
		return middleware.WriteError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid username or password", nil)
	}
	if h.bans == nil {
		return middleware.WriteError(c, http.StatusServiceUnavailable, "MODERATION_UNAVAILABLE", "Unable to check account status", nil)
	}
	banned, err := h.bans.IsUserBanned(u.ID)
	if err != nil {
		return middleware.WriteError(c, http.StatusServiceUnavailable, "MODERATION_UNAVAILABLE", "Unable to check account status", nil)
	}
	if banned {
		return middleware.WriteError(c, http.StatusForbidden, "USER_BANNED", "Account is banned", nil)
	}

	// Generate token
	token, err := h.sessions.GenerateToken(u.ID, u.Username)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to generate token", nil)
	}

	return c.JSON(http.StatusOK, AuthResponse{
		Token: token,
		User:  *u,
	})
}

// SetSetupToken sets the code required to create the first (admin) account.
// Without one, no first account can be registered.
func (h *AuthHandler) SetSetupToken(token string) {
	h.setupToken = strings.ToUpper(strings.TrimSpace(token))
}

// IsSetupToken reports whether code is the first-admin setup token.
func (h *AuthHandler) IsSetupToken(code string) bool {
	code = strings.ToUpper(strings.TrimSpace(code))
	return h.setupToken != "" && subtle.ConstantTimeCompare([]byte(code), []byte(h.setupToken)) == 1
}

// SetupCodeValid reports whether code is the setup token and setup is still
// pending (no account exists yet).
func (h *AuthHandler) SetupCodeValid(code string) bool {
	if !h.IsSetupToken(code) {
		return false
	}
	n, err := h.userStore.CountUsers()
	return err == nil && n == 0
}

func inviteError(c echo.Context, err error) error {
	switch {
	case errors.Is(err, invite.ErrInviteNotFound):
		return middleware.WriteError(c, http.StatusBadRequest, "INVITE_NOT_FOUND", "Invite code is invalid", nil)
	case errors.Is(err, invite.ErrInviteUsed):
		return middleware.WriteError(c, http.StatusBadRequest, "INVITE_USED", "This invite code has already been used", nil)
	case errors.Is(err, invite.ErrInviteExpired):
		return middleware.WriteError(c, http.StatusBadRequest, "INVITE_EXPIRED", "This invite code has expired", nil)
	}
	return middleware.WriteError(c, http.StatusBadRequest, "INVALID_INVITE", "Invite code is invalid", nil)
}

// Register handles POST /api/auth/register
func (h *AuthHandler) Register(c echo.Context) error {
	var req RegisterRequest
	if err := c.Bind(&req); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid request body", nil)
	}

	// Trim and normalize
	req.Username = strings.TrimSpace(strings.ToLower(req.Username))
	req.Password = strings.TrimSpace(req.Password)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	req.InviteCode = strings.TrimSpace(strings.ToUpper(req.InviteCode))

	// Validate username
	if err := ValidateUsername(req.Username); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "USERNAME_INVALID", err.Error(), nil)
	}

	// Validate password
	if err := ValidatePassword(req.Password); err != nil {
		return middleware.WriteError(c, http.StatusBadRequest, "PASSWORD_TOO_WEAK", err.Error(), nil)
	}

	// Check if username exists (the insert below still guards against races)
	existing, _ := h.userStore.GetUserByUsername(req.Username)
	if existing != nil {
		return middleware.WriteError(c, http.StatusConflict, "USERNAME_TAKEN", "Username is already taken", nil)
	}

	userCount, err := h.userStore.CountUsers()
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to check user count", nil)
	}
	firstUser := userCount == 0
	if firstUser {
		// The first account becomes Admin, so it needs the setup token from
		// the server log; otherwise whoever reaches a new server first owns it.
		if !h.IsSetupToken(req.InviteCode) {
			return middleware.WriteError(c, http.StatusForbidden, "SETUP_TOKEN_REQUIRED", "Enter the setup code from the server log to create the admin account", nil)
		}
	} else {
		if req.InviteCode == "" {
			return middleware.WriteError(c, http.StatusBadRequest, "INVITE_REQUIRED", "Referral invite code is required to register", nil)
		}
		if h.inviteStore == nil {
			return middleware.WriteError(c, http.StatusServiceUnavailable, "INVITES_UNAVAILABLE", "Invites are not available", nil)
		}
		if _, err := h.inviteStore.ValidateCode(req.InviteCode); err != nil {
			return inviteError(c, err)
		}
	}

	// Hash password
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), 12)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process password", nil)
	}

	newUser := &user.User{
		Username:     req.Username,
		PasswordHash: string(hash),
		DisplayName:  req.DisplayName,
	}
	if firstUser {
		err = h.userStore.CreateFirstAdmin(newUser)
	} else {
		// Claiming the invite and creating the user happen in one transaction,
		// so an invite can only ever be used once.
		err = h.userStore.CreateMemberWithClaim(newUser, func(tx *sql.Tx, userID string) error {
			return h.inviteStore.ClaimTx(tx, req.InviteCode, userID)
		})
	}
	switch {
	case errors.Is(err, user.ErrUsernameTaken):
		return middleware.WriteError(c, http.StatusConflict, "USERNAME_TAKEN", "Username is already taken", nil)
	case errors.Is(err, user.ErrNotFirstUser):
		return middleware.WriteError(c, http.StatusConflict, "SETUP_COMPLETE", "The admin account already exists; ask for an invite code", nil)
	case errors.Is(err, invite.ErrInviteUsed):
		return inviteError(c, err)
	case err != nil:
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create user", nil)
	}

	// Generate token
	token, err := h.sessions.GenerateToken(newUser.ID, newUser.Username)
	if err != nil {
		return middleware.WriteError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to generate token", nil)
	}

	return c.JSON(http.StatusCreated, AuthResponse{
		Token: token,
		User:  *newUser,
	})
}

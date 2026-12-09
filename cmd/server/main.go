package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/channel"
	"github.com/abdafwann/peace-parrot/internal/database"
	"github.com/abdafwann/peace-parrot/internal/invite"
	"github.com/abdafwann/peace-parrot/internal/message"
	"github.com/abdafwann/peace-parrot/internal/moderation"
	"github.com/abdafwann/peace-parrot/internal/server"
	"github.com/abdafwann/peace-parrot/internal/soundboard"
	"github.com/abdafwann/peace-parrot/internal/upload"
	"github.com/abdafwann/peace-parrot/internal/user"
	"github.com/abdafwann/peace-parrot/internal/voice"
	"github.com/abdafwann/peace-parrot/internal/websocket"
	"github.com/abdafwann/peace-parrot/pkg/config"
	dbpkg "github.com/abdafwann/peace-parrot/pkg/database"
	"github.com/abdafwann/peace-parrot/pkg/middleware"
	"github.com/labstack/echo/v4"
	echomw "github.com/labstack/echo/v4/middleware"
)

func main() {
	if len(os.Args) > 1 {
		os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
	}

	// Load configuration
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}

	// Run migrations
	log.Println("Running database migrations...")
	if err := database.RunMigrations(cfg.Database.Path, cfg.Database.MigrationsDir); err != nil {
		log.Fatalf("Migration failed: %v", err)
	}
	log.Println("Migrations complete!")

	// Initialize database connection
	db, err := dbpkg.New(cfg.Database.Path)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer db.Close()
	log.Println("Database connected!")

	// Login sessions: opaque tokens stored hashed in the database.
	sessions := auth.NewSessionManager(db, time.Duration(cfg.Session.TTLDays)*24*time.Hour)
	go func() {
		for ; ; time.Sleep(time.Hour) {
			if err := sessions.DeleteExpired(); err != nil {
				log.Printf("session cleanup failed: %v", err)
			}
		}
	}()

	// Initialize WebSocket hub
	hub := websocket.NewHub()
	go hub.Run()
	log.Println("WebSocket hub started")

	// Initialize stores and handlers
	userStore := user.NewStore(db)
	inviteStore := invite.NewStore(db)
	inviteHandler := invite.NewHandler(inviteStore)
	moderationStore := moderation.NewStore(db)
	authHandler := auth.NewAuthHandler(userStore, inviteStore, sessions, moderationStore)
	authHandler.SetSocketCloser(hub)
	if err := configureSetupToken(authHandler, inviteHandler, userStore, cfg.Server.AdminSetupToken); err != nil {
		log.Fatalf("Failed to prepare admin setup: %v", err)
	}
	requireAuth := auth.AuthMiddleware(sessions, moderationStore)

	// Channel handler
	channelStore := channel.NewStore(db)
	channelHandler := channel.NewHandler(channelStore)

	// Message handler
	messageStore := message.NewStore(db)
	messageHandler := message.NewHandler(messageStore, userStore)
	messageHandler.SetMessageNotifier(func(msg *message.Message, requestID string) {
		hub.BroadcastToChannel(msg.ChannelID, "message", map[string]interface{}{
			"channelId": msg.ChannelID, "id": msg.ID, "requestId": requestID,
			"authorId": msg.AuthorID, "authorName": msg.AuthorName, "authorAvatarUrl": msg.AuthorAvatarURL,
			"content": msg.Content, "attachments": msg.Attachments, "createdAt": msg.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	})
	messageHandler.SetEditNotifier(func(msg *message.Message) {
		editedAt := ""
		if msg.EditedAt != nil {
			editedAt = msg.EditedAt.UTC().Format(time.RFC3339Nano)
		}
		hub.BroadcastToChannel(msg.ChannelID, "message_edit", map[string]string{
			"channelId": msg.ChannelID, "messageId": msg.ID, "content": msg.Content, "editedAt": editedAt,
		})
	})
	messageHandler.SetDeleteNotifier(func(channelID, messageID string) {
		hub.BroadcastToChannel(channelID, "message_delete", map[string]string{"channelId": channelID, "messageId": messageID})
	})
	messageHandler.SetChannelChecker(channelStore)
	reactionHandler := message.NewReactionHandler(messageStore)
	reactionHandler.SetReactionNotifier(func(channelID, messageID string) {
		hub.BroadcastToChannel(channelID, "reaction_changed", map[string]string{"channelId": channelID, "messageId": messageID})
	})
	pinHandler := message.NewPinHandler(messageStore)

	// Uploads: every file reference in messages, profiles, and sounds must
	// point to a recorded upload owned by the user.
	uploadStore := upload.NewStore(db)
	messageHandler.SetUploadLookup(uploadStore)

	// User handler
	userHandler := user.NewHandler(userStore)
	userHandler.SetUploadLookup(uploadStore)
	userHandler.SetProfileUpdateNotifier(func(profile user.UserResponse) {
		hub.BroadcastAll("user_profile_updated", profile)
	})
	userHandler.SetBlocksUpdateNotifier(func(ownerID string) { hub.SendToUser(ownerID, "user_blocks_updated", nil) })

	// Server settings handler
	serverStore := server.NewStore(db)
	serverHandler := server.NewHandler(serverStore, userStore, moderationStore, hub)

	// Soundboard handler
	soundboardStore := soundboard.NewStore(db)
	soundboardHandler := soundboard.NewHandler(soundboardStore, hub, userStore)
	soundboardHandler.SetUploadLookup(uploadStore)

	// Voice handler - needs broadcast function from hub
	var wsHandler *WebSocketHandler
	voiceHandler := voice.NewHandler(
		func(userIDs []string, eventType string, payload interface{}) {
			for _, userID := range userIDs {
				if strings.HasPrefix(eventType, "webrtc_") {
					if wsHandler != nil {
						wsHandler.sendVoiceSignal(userID, eventType, payload)
					}
				} else if eventType == "voice_room_state" {
					hub.QueueToUser(userID, eventType, payload)
				} else {
					hub.SendToUser(userID, eventType, payload)
				}
			}
		},
		func(eventType string, payload interface{}) {
			hub.BroadcastAll(eventType, payload)
		},
	)
	voiceHandler.SetMuteChecker(moderationStore)
	voiceHandler.SetBanChecker(moderationStore)
	voiceHandler.SetVoiceAccessChecker(moderationStore)
	voiceHandler.SetChannelChecker(channelStore)
	serverHandler.SetVoiceMuteNotifier(voiceHandler.SetAdminMute)
	serverHandler.SetSessionRevoker(sessions.RevokeUser)

	stunURLs := cfg.Voice.STUNURLs
	if len(stunURLs) == 0 {
		stunURLs = voice.DefaultSTUNURLs
	}
	if err := voiceHandler.GetSFU().Configure(voice.NetworkConfig{
		UDPPort:   cfg.Voice.UDPPort,
		PublicIPs: cfg.Voice.PublicIPs,
		STUNURLs:  stunURLs,
	}); err != nil {
		log.Fatalf("Failed to configure voice networking: %v", err)
	}
	if cfg.Voice.UDPPort > 0 {
		log.Printf("Voice media on UDP port %d (public IPs: %v)", cfg.Voice.UDPPort, cfg.Voice.PublicIPs)
	}
	turn := voice.TURNConfig{URLs: cfg.Voice.TURNURLs, Secret: cfg.Voice.TURNSecret}

	e := newEcho(cfg)

	// Health check endpoint
	e.GET("/health", healthCheck(db))

	// WebSocket endpoint
	wsHandler = NewWebSocketHandler(hub, voiceHandler, sessions, cfg.Server.AllowedOrigins, moderationStore)
	wsHandler.SetSoundboard(soundboardStore)
	e.GET("/ws", wsHandler.HandleWebSocket)

	// API routes
	api := e.Group("/api")

	// Server settings routes (public view, admin protected updates)
	api.GET("/server", serverHandler.GetServerSettings, requireAuth)
	api.GET("/server/roles", serverHandler.ListRoles, requireAuth)

	// Admin protected server routes
	adminServer := api.Group("/server", requireAuth, auth.RequireAdminMiddleware(userStore))
	adminServer.PATCH("", serverHandler.UpdateServerSettings)
	adminServer.POST("/icon", serverHandler.UploadServerIcon)
	adminServer.GET("/bans", serverHandler.ListBans)
	adminServer.POST("/bans/:userId", serverHandler.BanUser)
	adminServer.DELETE("/bans/:userId", serverHandler.UnbanUser)
	adminServer.POST("/kicks/:userId", serverHandler.KickUser)
	adminServer.POST("/mutes/:userId", serverHandler.MuteUser)
	adminServer.DELETE("/mutes/:userId", serverHandler.UnmuteUser)
	adminServer.PATCH("/members/:userId/role", serverHandler.UpdateMemberRole)
	adminServer.POST("/roles", serverHandler.CreateRole)
	adminServer.PATCH("/roles/:id", serverHandler.UpdateRole)
	adminServer.POST("/roles/:id/icon", serverHandler.UploadRoleIcon)
	adminServer.DELETE("/roles/:id", serverHandler.DeleteRole)

	// Users routes
	api.GET("/users", userHandler.List, requireAuth)
	userHandler.RegisterBlockRoutes(api, requireAuth)
	api.GET("/users/me", userHandler.GetMe, requireAuth)
	api.PATCH("/users/me", userHandler.UpdateMe, requireAuth)

	// Rate limiters
	registerLimiter := auth.NewRateLimiter(5, time.Minute)
	uploadLimiter := auth.NewRateLimiter(15, time.Minute)
	searchLimiter := auth.NewRateLimiter(30, time.Minute)

	// Auth routes (public)
	authGroup := api.Group("/auth")
	authGroup.POST("/login", authHandler.Login)
	authGroup.POST("/register", authHandler.Register, auth.RateLimitMiddleware(registerLimiter))
	authGroup.POST("/logout", authHandler.Logout, requireAuth)
	authGroup.POST("/password", authHandler.ChangePassword, requireAuth)
	api.GET("/voice/ice-servers", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]interface{}{
			"iceServers": voice.ClientICEServers(stunURLs, turn, auth.GetUserID(c), time.Now()),
		})
	}, requireAuth)
	authGroup.POST("/logout-all", authHandler.LogoutAll, requireAuth)

	// Invites routes
	api.GET("/invites/validate/:code", inviteHandler.Validate)
	api.GET("/invites", inviteHandler.List, requireAuth)
	api.POST("/invites", inviteHandler.Create, requireAuth)

	// Channel routes
	channels := api.Group("/channels")
	channels.GET("", channelHandler.List, requireAuth)
	channels.POST("", channelHandler.Create, requireAuth, auth.RequireAdminMiddleware(userStore))
	channels.PATCH("/reorder", channelHandler.Reorder, requireAuth, auth.RequireAdminMiddleware(userStore))
	channels.GET("/:id", channelHandler.Get, requireAuth)
	channels.PATCH("/:id", channelHandler.Update, requireAuth, auth.RequireAdminMiddleware(userStore))
	channels.DELETE("/:id", channelHandler.Delete, requireAuth, auth.RequireAdminMiddleware(userStore))

	// Message routes
	channels.GET("/:id/messages", messageHandler.List, requireAuth)
	channels.POST("/:id/messages", messageHandler.Create, requireAuth)

	// Pin routes
	channels.GET("/:id/pins", pinHandler.ListPins, requireAuth)
	channels.POST("/:id/pins/:messageId", pinHandler.Pin, requireAuth)
	channels.DELETE("/:id/pins/:messageId", pinHandler.Unpin, requireAuth)

	// Message CRUD routes
	messages := api.Group("/messages")
	messages.Use(requireAuth)
	messages.PATCH("/:id", messageHandler.Update)
	messages.DELETE("/:id", messageHandler.Delete)
	messages.GET("/search", messageHandler.Search, auth.RateLimitMiddleware(searchLimiter))

	// Reaction routes
	messages.POST("/:id/reactions", reactionHandler.AddReaction)
	messages.DELETE("/:id/reactions/:emoji", reactionHandler.RemoveReaction)
	messages.GET("/:id/reactions", reactionHandler.GetReactions)

	// Soundboard routes
	api.GET("/soundboard", soundboardHandler.List, requireAuth)
	api.POST("/soundboard", soundboardHandler.Create, requireAuth, auth.RateLimitMiddleware(uploadLimiter))
	api.DELETE("/soundboard/:id", soundboardHandler.Delete, requireAuth)

	// File / Media upload routes
	uploadHandler := upload.NewHandler(uploadStore, "uploads")
	api.POST("/upload", uploadHandler.UploadFile, requireAuth, auth.RateLimitMiddleware(uploadLimiter))

	upload.RegisterPrivateFiles(e, "uploads", requireAuth)

	// Serve frontend SPA web assets if present
	if _, err := os.Stat("web/dist"); err == nil {
		registerFrontendAssets(e, "web/dist/assets")
		e.GET("/*", func(c echo.Context) error {
			path := c.Request().URL.Path
			// Do not intercept API, WebSocket, or Uploads endpoints
			if strings.HasPrefix(path, "/api") || strings.HasPrefix(path, "/ws") || strings.HasPrefix(path, "/uploads") {
				return echo.ErrNotFound
			}
			// If physical file exists in web/dist, serve it (e.g. favicon, manifest, etc.)
			filePath := filepath.Join("web/dist", filepath.Clean(path))
			if info, err := os.Stat(filePath); err == nil && !info.IsDir() {
				return c.File(filePath)
			}
			// Otherwise fallback to index.html for SPA client-side routing
			return c.File("web/dist/index.html")
		})
	}

	// Start server
	addr := fmt.Sprintf(":%s", cfg.Server.Port)
	go func() {
		log.Printf("Starting PeaceParrot server on %s", addr)
		if err := e.Start(addr); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server error: %v", err)
		}
	}()

	// Graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.Shutdown(ctx); err != nil {
		log.Fatalf("Server forced to shutdown: %v", err)
	}
	log.Println("Server stopped")
}

func registerFrontendAssets(e *echo.Echo, dir string) {
	assetsGroup := e.Group("/assets", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Response().Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			return next(c)
		}
	})
	assetsGroup.Static("/", dir)
}

// healthCheck returns server health status
func healthCheck(db *dbpkg.DB) echo.HandlerFunc {
	return func(c echo.Context) error {
		// Check database connectivity
		if err := db.Ping(); err != nil {
			return middleware.WriteError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Database connection failed", nil)
		}

		return c.JSON(http.StatusOK, map[string]string{
			"status": "healthy",
			"time":   time.Now().UTC().Format(time.RFC3339),
		})
	}
}

// clientIPExtractor reads the client address from X-Forwarded-For, believing
// only hops added by trusted proxies so direct clients cannot spoof it.
// Without TRUSTED_PROXIES, loopback and private networks count as the proxy.
// Config validation has already rejected malformed entries.
func clientIPExtractor(trusted []string) echo.IPExtractor {
	nets, _ := config.ParseTrustedProxies(trusted)
	if nets == nil {
		return echo.ExtractIPFromXFFHeader()
	}
	options := []echo.TrustOption{
		echo.TrustLoopback(false),
		echo.TrustLinkLocal(false),
		echo.TrustPrivateNet(false),
	}
	for _, network := range nets {
		options = append(options, echo.TrustIPRange(network))
	}
	return echo.ExtractIPFromXFFHeader(options...)
}

// newEcho builds the Echo instance with the global middleware, client IP
// policy and server timeouts shared by every route.
func newEcho(cfg *config.Config) *echo.Echo {
	e := echo.New()
	e.HideBanner = true
	e.IPExtractor = clientIPExtractor(cfg.Server.TrustedProxies)
	e.Server.ReadHeaderTimeout = 10 * time.Second
	e.Server.ReadTimeout = time.Duration(cfg.Server.ReadTimeout) * time.Second
	e.Server.WriteTimeout = time.Duration(cfg.Server.WriteTimeout) * time.Second
	e.Server.IdleTimeout = 120 * time.Second

	e.Use(middleware.PanicRecoveryMiddleware)
	e.Use(middleware.RequestLoggerMiddleware)
	e.Use(middleware.SecurityHeadersMiddleware())
	e.Use(middleware.CORSMiddleware(cfg.Server.AllowedOrigins...))
	// Uploads are 10 MB plus multipart framing; everything else is far smaller.
	e.Use(echomw.BodyLimit("12M"))
	return e
}

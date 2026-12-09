package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/voice"
	"github.com/abdafwann/peace-parrot/internal/websocket"
	"github.com/google/uuid"
	gws "github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
)

// WebSocketHandler handles WebSocket connections
type WebSocketHandler struct {
	hub          *websocket.Hub
	voiceHandler *voice.Handler
	sessions     *auth.SessionManager
	// sessionRecheck is how often an open WebSocket re-checks its session.
	// The check renews the session, and catches expiry and revocations made
	// outside this process (such as the reset-password command).
	sessionRecheck time.Duration
	bans           auth.BanChecker
	upgrader       gws.Upgrader
	voiceMu        sync.Mutex
	voiceOwners    map[string]string
	signalOwners   sync.Map // user ID -> owning connection ID
	soundboard     *soundboardPlayer
}

func (h *WebSocketHandler) sendVoiceSignal(userID, eventType string, payload interface{}) {
	if owner, ok := h.signalOwners.Load(userID); ok {
		h.hub.SendToClient(owner.(string), eventType, payload)
	}
}

// NewWebSocketHandler creates a new WebSocket handler
func NewWebSocketHandler(hub *websocket.Hub, voiceHandler *voice.Handler, sessions *auth.SessionManager, allowedOrigins []string, bans auth.BanChecker) *WebSocketHandler {
	allowAll := false
	for _, o := range allowedOrigins {
		if o == "*" {
			allowAll = true
			break
		}
	}

	u := gws.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin: func(r *http.Request) bool {
			if allowAll || len(allowedOrigins) == 0 {
				return true
			}
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			for _, o := range allowedOrigins {
				if origin == o {
					return true
				}
			}
			return false
		},
	}

	return &WebSocketHandler{
		hub:            hub,
		voiceHandler:   voiceHandler,
		sessions:       sessions,
		sessionRecheck: time.Minute,
		bans:           bans,
		voiceOwners:    make(map[string]string),
		upgrader:       u,
	}
}

// wsAuthSubprotocol is the subprotocol name that precedes the token.
const wsAuthSubprotocol = "roompeak-auth"

// HandleWebSocket handles incoming WebSocket connections
func (h *WebSocketHandler) HandleWebSocket(c echo.Context) error {
	// Browsers cannot set headers on a WebSocket, so the token travels as the
	// second subprotocol: new WebSocket(url, ["roompeak-auth", token]). Other
	// clients may use an Authorization header. Query-string tokens are not
	// accepted because URLs end up in proxy and access logs.
	var token, subprotocol string
	if protocols := c.Request().Header.Get("Sec-WebSocket-Protocol"); protocols != "" {
		parts := strings.Split(protocols, ",")
		if len(parts) == 2 && strings.TrimSpace(parts[0]) == wsAuthSubprotocol {
			subprotocol = wsAuthSubprotocol
			token = strings.TrimSpace(parts[1])
		}
	}
	if token == "" {
		if authHeader := c.Request().Header.Get("Authorization"); strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimPrefix(authHeader, "Bearer ")
		}
	}

	if token == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "token required"})
	}

	claims, err := h.sessions.ValidateToken(token)
	if err != nil {
		log.Printf("WebSocket: Invalid token: %v", err)
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "invalid token"})
	}

	userID := claims.UserID
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "invalid token: no user ID"})
	}
	if h.bans == nil {
		return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "unable to check account status"})
	}
	banned, err := h.bans.IsUserBanned(userID)
	if err != nil {
		return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "unable to check account status"})
	}
	if banned {
		return c.JSON(http.StatusForbidden, map[string]string{"error": "account is banned"})
	}

	var responseHeader http.Header
	if subprotocol != "" {
		responseHeader = http.Header{"Sec-WebSocket-Protocol": []string{subprotocol}}
	}

	// Upgrade HTTP connection to WebSocket
	conn, err := h.upgrader.Upgrade(c.Response(), c.Request(), responseHeader)
	if err != nil {
		log.Printf("WebSocket: Upgrade failed: %v", err)
		return err
	}

	// Create client
	client := websocket.NewClient(generateClientID(), userID, claims.Username, conn)
	client.SessionID = claims.SessionID
	client.PrepareRead()

	// Register client with hub
	h.hub.Register(client)
	// A ban or logout may have happened between the initial checks and
	// registration, before DisconnectUser/DisconnectSession could see us.
	banned, err = h.bans.IsUserBanned(userID)
	if err != nil || banned {
		client.Close(gws.ClosePolicyViolation, "account banned")
		h.hub.Unregister(client)
		return nil
	}
	if _, err := h.sessions.ValidateToken(token); err != nil {
		client.Close(gws.ClosePolicyViolation, "session ended")
		h.hub.Unregister(client)
		return nil
	}
	go client.WritePump()
	h.hub.Activate(client)
	log.Printf("WebSocket: User %s (%s) connected", userID, claims.Username)

	// Send initial active voice room states to newly connected client
	h.voiceHandler.SendSnapshots(func(state voice.VoiceRoomStatePayload) {
		h.hub.QueueToClient(client.ID, "voice_room_state", state)
	})

	// Start goroutine to read messages
	go func() {
		// The session is re-checked periodically (which also renews it), so
		// the socket closes on expiry or revocation from anywhere.
		stop := make(chan struct{})
		defer close(stop)
		go h.watchSession(client, token, stop)
		h.readPump(client)
	}()

	return nil
}

// readPump reads messages from the WebSocket connection
func (h *WebSocketHandler) readPump(client *websocket.Client) {
	defer func() {
		// Cleanup on disconnect
		h.hub.Unregister(client)
		h.voiceMu.Lock()
		if h.voiceOwners[client.UserID] == client.ID {
			delete(h.voiceOwners, client.UserID)
			h.signalOwners.Delete(client.UserID)
			h.voiceHandler.RemoveUser(client.UserID)
		}
		h.voiceMu.Unlock()
		client.Close(gws.CloseNormalClosure, "")
		log.Printf("WebSocket: User %s disconnected", client.UserID)
	}()

	for {
		_, messageBytes, err := client.Conn.ReadMessage()
		if err != nil {
			if gws.IsUnexpectedCloseError(err, gws.CloseGoingAway, gws.CloseAbnormalClosure) {
				log.Printf("WebSocket: Read error: %v", err)
			}
			break
		}

		// Parse message
		var msg websocket.Message
		if err := json.Unmarshal(messageBytes, &msg); err != nil {
			log.Printf("WebSocket: Failed to parse message: %v", err)
			continue
		}

		// Route message to handler
		h.safeHandleMessage(client, &msg)
	}
}

// safeHandleMessage keeps a panic in one event handler from terminating the
// whole server process. HTTP panics are handled by middleware; WebSocket
// handlers run on their own goroutines and need their own recovery.
func (h *WebSocketHandler) safeHandleMessage(client *websocket.Client, msg *websocket.Message) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("PANIC in WebSocket handler type=%s user=%s: %v\n%s", msg.Type, client.UserID, r, debug.Stack())
		}
	}()
	h.handleMessage(client, msg)
}

// handleMessage routes messages to appropriate handlers
func (h *WebSocketHandler) handleMessage(client *websocket.Client, msg *websocket.Message) {
	log.Printf("[WS] Route message type=%s from user=%s", msg.Type, client.UserID)
	switch msg.Type {
	case "voice_join", "voice_leave", "voice_state_update", "speaking", "webrtc_offer", "webrtc_answer", "webrtc_ice":
		h.voiceMu.Lock()
		defer h.voiceMu.Unlock()
		if msg.Type != "voice_join" && h.voiceOwners[client.UserID] != client.ID {
			return
		}
	}

	switch msg.Type {
	case "channel_join":
		// Subscribe client to channel
		result := h.handleChannelJoin(client, msg.Payload, msg.ChannelID)
		if result != nil {
			log.Printf("[WS] Subscribed client to channel: %s", result.ChannelID)
		}

	case "voice_join":
		var requested voice.VoiceJoinPayload
		if err := json.Unmarshal(msg.Payload, &requested); err != nil || requested.ChannelID == "" {
			return
		}
		if err := h.voiceHandler.ValidateVoiceJoin(client.UserID, requested); err != nil {
			log.Printf("Voice join error: %v", err)
			return
		}
		if owner := h.voiceOwners[client.UserID]; owner != "" {
			channels := h.voiceHandler.GetUserChannels(client.UserID)
			if owner != client.ID || (len(channels) > 0 && channels[0] != requested.ChannelID) {
				h.signalOwners.Delete(client.UserID)
				h.voiceHandler.RemoveUser(client.UserID)
				delete(h.voiceOwners, client.UserID)
			}
		}
		_, err := h.voiceHandler.HandleVoiceJoin(client.UserID, client.Username, msg.Payload)
		if err != nil {
			log.Printf("Voice join error: %v", err)
			return
		}
		h.voiceOwners[client.UserID] = client.ID
		h.signalOwners.Store(client.UserID, client.ID)

	case "voice_leave":
		err := h.voiceHandler.HandleVoiceLeave(client.UserID, msg.Payload)
		if err != nil {
			log.Printf("Voice leave error: %v", err)
		} else {
			delete(h.voiceOwners, client.UserID)
			h.signalOwners.Delete(client.UserID)
		}

	case "voice_state_update":
		err := h.voiceHandler.HandleVoiceStateUpdate(client.UserID, msg.Payload)
		if err != nil {
			log.Printf("Voice state update error: %v", err)
		}

	case "speaking":
		err := h.voiceHandler.HandleSpeaking(client.UserID, msg.Payload)
		if err != nil {
			log.Printf("Speaking error: %v", err)
		}

	case "webrtc_offer":
		result, err := h.voiceHandler.HandleWebRTCOffer(client.UserID, msg.Payload)
		if err != nil {
			log.Printf("[WS] WebRTC offer error: %v", err)
			return
		}
		// Send WebRTC answer back to user
		h.sendVoiceSignal(client.UserID, "webrtc_answer", result)

	case "webrtc_answer":
		err := h.voiceHandler.HandleWebRTCAnswer(client.UserID, msg.Payload)
		if err != nil {
			log.Printf("[WS] WebRTC answer error: %v", err)
		}

	case "soundboard_play":
		h.handleSoundboardPlay(client, msg.Payload, msg.ChannelID)

	case "webrtc_ice":
		err := h.voiceHandler.HandleWebRTCICE(client.UserID, msg.Payload)
		if err != nil {
			log.Printf("[WS] WebRTC ICE error: %v", err)
		}

	case "typing_start":
		// Broadcast typing start to channel
		result := h.handleTyping(client, msg.Payload, msg.ChannelID)
		if result != nil {
			h.hub.BroadcastToChannel(result.ChannelID, "typing_start", result)
		}

	case "typing_stop":
		// Broadcast typing stop to channel
		result := h.handleTyping(client, msg.Payload, msg.ChannelID)
		if result != nil {
			h.hub.BroadcastToChannel(result.ChannelID, "typing_stop", result)
		}

	default:
		log.Printf("[WS] Unknown message type: %s", msg.Type)
	}

	// Catch-all log
	log.Printf("[WS] Message processed, type=%s channel=%s", msg.Type, msg.ChannelID)
}

type ChannelJoinPayload struct {
	ChannelID string `json:"channelId"`
}

type ChannelJoinResponse struct {
	ChannelID string `json:"channelId"`
}

type TypingPayload struct {
	ChannelID string `json:"channelId"`
}

type TypingResponse struct {
	ChannelID string `json:"channelId"`
	UserID    string `json:"userId"`
	Username  string `json:"username"`
}

// handleChannelJoin subscribes client to a channel for broadcasts
func (h *WebSocketHandler) handleChannelJoin(client *websocket.Client, payload json.RawMessage, channelIDFromMsg string) *ChannelJoinResponse {
	var joinPayload ChannelJoinPayload
	if err := json.Unmarshal(payload, &joinPayload); err != nil {
		log.Printf("[WS] channel_join: failed to unmarshal: %v", err)
	}

	channelID := joinPayload.ChannelID
	if channelID == "" {
		channelID = channelIDFromMsg
	}

	if channelID == "" {
		return nil
	}

	// Subscribe client to channel
	client.Subscribe(channelID)
	log.Printf("[WS] Client %s (%s) subscribed to channel %s", client.ID, client.Username, channelID)

	return &ChannelJoinResponse{
		ChannelID: channelID,
	}
}

// handleTyping handles typing start/stop
func (h *WebSocketHandler) handleTyping(client *websocket.Client, payload json.RawMessage, channelIDFromMsg string) *TypingResponse {
	var typingPayload TypingPayload
	if err := json.Unmarshal(payload, &typingPayload); err != nil {
		return nil
	}

	channelID := typingPayload.ChannelID
	if channelID == "" {
		channelID = channelIDFromMsg
	}
	if channelID == "" {
		return nil
	}

	username := client.Username
	if username == "" {
		username = "User"
	}

	return &TypingResponse{
		ChannelID: channelID,
		UserID:    client.UserID,
		Username:  username,
	}
}

// generateClientID generates a unique client ID
func generateClientID() string {
	return fmt.Sprintf("client-%s", uuid.New().String())
}

func (h *WebSocketHandler) watchSession(client *websocket.Client, token string, stop <-chan struct{}) {
	ticker := time.NewTicker(h.sessionRecheck)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			_, err := h.sessions.ValidateToken(token)
			if errors.Is(err, auth.ErrTokenInvalid) || errors.Is(err, auth.ErrTokenExpired) {
				client.Close(gws.ClosePolicyViolation, "session ended")
				return
			}
		}
	}
}

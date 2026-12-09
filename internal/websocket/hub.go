package websocket

import (
	"encoding/json"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// WriteWait is the time allowed to write a single frame to the peer.
	WriteWait = 10 * time.Second
	// PongWait is the time allowed to read the next pong (or any frame) from the peer.
	PongWait = 60 * time.Second
	// PingPeriod must be shorter than PongWait.
	PingPeriod = (PongWait * 9) / 10
	// MaxMessageSize limits a single inbound frame. SDP offers are the largest
	// legitimate payloads and stay well below this.
	MaxMessageSize = 64 * 1024
	// sendBufferSize is the number of queued outbound frames per connection.
	// A client that falls this far behind is disconnected.
	sendBufferSize = 256
)

// Client represents a WebSocket connection.
type Client struct {
	ID       string
	UserID   string
	Username string
	Conn     *websocket.Conn
	Channels map[string]bool // subscribed channels
	// SessionID identifies the login session that opened this connection,
	// so logging out closes it. It is set before the client is registered.
	SessionID string

	mu          sync.RWMutex
	active      atomic.Bool
	closeReason atomic.Value // string; set before a nil frame is queued
	send        chan []byte
	done        chan struct{}
	closeOnce   sync.Once
}

// NewClient creates a connection whose outbound frames are written by WritePump.
func NewClient(id, userID, username string, conn *websocket.Conn) *Client {
	return &Client{
		ID:       id,
		UserID:   userID,
		Username: username,
		Conn:     conn,
		Channels: make(map[string]bool),
		send:     make(chan []byte, sendBufferSize),
		done:     make(chan struct{}),
	}
}

// enqueue queues a frame without blocking. It returns false when the client
// is not keeping up or has been closed.
func (c *Client) enqueue(data []byte) bool {
	if c.send == nil {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.send <- data:
		return true
	default:
		return false
	}
}

// Close sends a close frame with the given reason and closes the connection.
// The read pump then observes the error and performs the normal cleanup.
func (c *Client) Close(code int, reason string) {
	c.closeOnce.Do(func() {
		// Send the close frame before stopping the writer, which closes the
		// socket on exit. WriteControl is safe alongside WritePump's writes.
		if c.Conn != nil {
			_ = c.Conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
		}
		if c.done != nil {
			close(c.done)
		}
		if c.Conn != nil {
			_ = c.Conn.Close()
		}
	})
}

// WritePump is the only writer of data frames for the connection. It must run
// in its own goroutine for the lifetime of the connection.
func (c *Client) WritePump() {
	ticker := time.NewTicker(PingPeriod)
	defer func() {
		ticker.Stop()
		_ = c.Conn.Close()
	}()
	for {
		select {
		case data := <-c.send:
			if data == nil {
				// Queued close: everything before it has been written.
				reason, _ := c.closeReason.Load().(string)
				c.Close(websocket.ClosePolicyViolation, reason)
				return
			}
			_ = c.Conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if err := c.Conn.WriteMessage(websocket.TextMessage, data); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.Conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if err := c.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

// PrepareRead applies the inbound size limit and keepalive deadline.
func (c *Client) PrepareRead() {
	c.Conn.SetReadLimit(MaxMessageSize)
	_ = c.Conn.SetReadDeadline(time.Now().Add(PongWait))
	c.Conn.SetPongHandler(func(string) error {
		return c.Conn.SetReadDeadline(time.Now().Add(PongWait))
	})
}

// Hub manages all WebSocket connections. All outbound events pass through the
// hub goroutine so that each connection receives them in a single order. The
// hub goroutine never performs network I/O.
type Hub struct {
	clients    map[string]*Client
	register   chan registerRequest
	unregister chan *Client
	broadcast  chan *Message
	mu         sync.RWMutex
}

type registerRequest struct {
	client *Client
	done   chan struct{}
}

// Message represents a WebSocket message.
type Message struct {
	Type           string          `json:"type"`
	ChannelID      string          `json:"channelId,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	targetClientID string
	targetUserID   string
	activate       *Client
	closeReason    string // when set, matching clients are closed after this event
}

// NewHub creates a new WebSocket hub.
func NewHub() *Hub {
	return &Hub{
		clients:    make(map[string]*Client),
		register:   make(chan registerRequest),
		unregister: make(chan *Client, 64),
		broadcast:  make(chan *Message, 1024),
	}
}

// PresencePayload represents a presence update event.
type PresencePayload struct {
	UserID   string `json:"userId"`
	Username string `json:"username,omitempty"`
	Status   string `json:"status"` // "online" or "offline"
}

// PresenceSyncPayload represents initial online users snapshot.
type PresenceSyncPayload struct {
	OnlineUserIDs []string `json:"onlineUserIds"`
}

func (h *Hub) getOnlineUserIDsLocked() []string {
	userSet := make(map[string]bool)
	for _, c := range h.clients {
		if c.UserID != "" && c.active.Load() {
			userSet[c.UserID] = true
		}
	}
	ids := make([]string, 0, len(userSet))
	for id := range userSet {
		ids = append(ids, id)
	}
	return ids
}

// GetOnlineUserIDs returns list of unique user IDs currently connected.
func (h *Hub) GetOnlineUserIDs() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.getOnlineUserIDsLocked()
}

// Run starts the hub loop.
func (h *Hub) Run() {
	for {
		select {
		case request := <-h.register:
			h.mu.Lock()
			h.clients[request.client.ID] = request.client
			h.mu.Unlock()
			close(request.done)

		case client := <-h.unregister:
			h.handleUnregister(client)

		case message := <-h.broadcast:
			if message.activate != nil {
				h.handleActivate(message.activate)
				continue
			}
			h.fanout(message)
		}
	}
}

func (h *Hub) handleUnregister(client *Client) {
	h.mu.Lock()
	if _, ok := h.clients[client.ID]; !ok {
		h.mu.Unlock()
		return
	}
	delete(h.clients, client.ID)
	hasOtherConnections := false
	for _, c := range h.clients {
		if c.UserID == client.UserID && c.active.Load() {
			hasOtherConnections = true
			break
		}
	}
	h.mu.Unlock()
	// Closing writes a frame; never do network I/O on the hub goroutine.
	go client.Close(websocket.CloseNormalClosure, "")

	if client.active.Load() && !hasOtherConnections && client.UserID != "" {
		// Called from the hub goroutine: fan out directly instead of sending
		// to h.broadcast, which could deadlock when the queue is full.
		h.fanout(newMessage("user_presence", "", PresencePayload{
			UserID:   client.UserID,
			Username: client.Username,
			Status:   "offline",
		}))
	}
}

func (h *Hub) handleActivate(client *Client) {
	h.mu.Lock()
	if _, ok := h.clients[client.ID]; !ok {
		h.mu.Unlock()
		return
	}
	client.active.Store(true)
	onlineIDs := h.getOnlineUserIDsLocked()
	h.mu.Unlock()
	sync := newMessage("presence_sync", "", PresenceSyncPayload{OnlineUserIDs: onlineIDs})
	sync.targetClientID = client.ID
	h.fanout(sync)
	h.fanout(newMessage("user_presence", "", PresencePayload{UserID: client.UserID, Username: client.Username, Status: "online"}))
}

// fanout queues a message for every matching connection without blocking.
// Connections whose queue is full are disconnected.
func (h *Hub) fanout(message *Message) {
	data, err := json.Marshal(message)
	if err != nil {
		log.Printf("WebSocket: Error marshaling %s: %v", message.Type, err)
		return
	}
	var slow []*Client
	h.mu.RLock()
	for _, client := range h.clients {
		if !client.active.Load() {
			continue
		}
		if message.targetClientID != "" && message.targetClientID != client.ID {
			continue
		}
		if message.targetUserID != "" && message.targetUserID != client.UserID {
			continue
		}
		if message.ChannelID != "" {
			client.mu.RLock()
			subscribed := client.Channels[message.ChannelID]
			client.mu.RUnlock()
			if !subscribed {
				continue
			}
		}
		if !client.enqueue(data) {
			slow = append(slow, client)
			continue
		}
		if message.closeReason != "" {
			client.closeReason.Store(message.closeReason)
			if !client.enqueue(nil) {
				slow = append(slow, client)
			}
		}
	}
	h.mu.RUnlock()
	for _, client := range slow {
		log.Printf("WebSocket: Disconnecting slow client %s (user %s)", client.ID, client.UserID)
		go client.Close(websocket.CloseTryAgainLater, "client too slow")
	}
}

func newMessage(eventType, channelID string, payload interface{}) *Message {
	return &Message{Type: eventType, ChannelID: channelID, Payload: MustMarshal(payload)}
}

func (h *Hub) queue(message *Message) {
	h.broadcast <- message
}

// Register registers a new client. The client receives nothing until Activate.
func (h *Hub) Register(client *Client) {
	done := make(chan struct{})
	h.register <- registerRequest{client: client, done: done}
	<-done
}

// Activate publishes presence only after the connection's authorization checks.
func (h *Hub) Activate(client *Client) {
	h.queue(&Message{activate: client})
}

// Unregister removes a client and closes its connection.
func (h *Hub) Unregister(client *Client) {
	h.unregister <- client
}

// QueueToClient sends an event to one connection.
func (h *Hub) QueueToClient(clientID, eventType string, payload interface{}) {
	m := newMessage(eventType, "", payload)
	m.targetClientID = clientID
	h.queue(m)
}

// QueueToUser sends an event to every connection of one user.
func (h *Hub) QueueToUser(userID, eventType string, payload interface{}) {
	m := newMessage(eventType, "", payload)
	m.targetUserID = userID
	h.queue(m)
}

// SendToUser sends an event to every connection of one user.
func (h *Hub) SendToUser(userID, eventType string, payload interface{}) {
	h.QueueToUser(userID, eventType, payload)
}

// SendToClient sends an event to one connection.
func (h *Hub) SendToClient(clientID, eventType string, payload interface{}) {
	h.QueueToClient(clientID, eventType, payload)
}

// BroadcastToChannel sends an event to every connection subscribed to a channel.
func (h *Hub) BroadcastToChannel(channelID, eventType string, payload interface{}) {
	h.queue(newMessage(eventType, channelID, payload))
}

// BroadcastAll sends an event to every active connection.
func (h *Hub) BroadcastAll(eventType string, payload interface{}) {
	h.queue(newMessage(eventType, "", payload))
}

// DisconnectUser closes every connection for a user with the given reason.
// The read pump performs the normal unregister and voice cleanup after the close.
func (h *Hub) DisconnectUser(userID, reason string) {
	h.mu.RLock()
	var clients []*Client
	for _, client := range h.clients {
		if client.UserID == userID {
			clients = append(clients, client)
		}
	}
	h.mu.RUnlock()
	for _, client := range clients {
		client.Close(websocket.ClosePolicyViolation, reason)
	}
}

// SendAndDisconnectUser delivers an event to every connection of a user and
// then closes those connections, so a well-behaved client sees the reason
// before the socket closes and a modified client cannot ignore it.
func (h *Hub) SendAndDisconnectUser(userID, eventType string, payload interface{}, reason string) {
	m := newMessage(eventType, "", payload)
	m.targetUserID = userID
	m.closeReason = reason
	h.queue(m)
}

// DisconnectSession closes every connection opened with the given session.
func (h *Hub) DisconnectSession(sessionID, reason string) {
	if sessionID == "" {
		return
	}
	h.mu.RLock()
	var clients []*Client
	for _, client := range h.clients {
		if client.SessionID == sessionID {
			clients = append(clients, client)
		}
	}
	h.mu.RUnlock()
	for _, client := range clients {
		client.Close(websocket.ClosePolicyViolation, reason)
	}
}

// DisconnectUserExceptSession closes a user's connections opened by any
// session other than keepSessionID.
func (h *Hub) DisconnectUserExceptSession(userID, keepSessionID, reason string) {
	h.mu.RLock()
	var clients []*Client
	for _, client := range h.clients {
		if client.UserID == userID && client.SessionID != keepSessionID {
			clients = append(clients, client)
		}
	}
	h.mu.RUnlock()
	for _, client := range clients {
		client.Close(websocket.ClosePolicyViolation, reason)
	}
}

// GetClientByUserID gets a client by user ID.
func (h *Hub) GetClientByUserID(userID string) *Client {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, client := range h.clients {
		if client.UserID == userID {
			return client
		}
	}
	return nil
}

// Subscribe subscribes a client to a channel.
func (c *Client) Subscribe(channelID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Channels == nil {
		c.Channels = make(map[string]bool)
	}
	c.Channels[channelID] = true
}

// Unsubscribe unsubscribes a client from a channel.
func (c *Client) Unsubscribe(channelID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.Channels, channelID)
}

// MustMarshal marshals or returns nil on error.
func MustMarshal(v interface{}) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("WebSocket: Error marshaling message: %v", err)
		return nil
	}
	return data
}

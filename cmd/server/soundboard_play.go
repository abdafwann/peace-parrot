package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/abdafwann/peace-parrot/internal/soundboard"
	"github.com/abdafwann/peace-parrot/internal/websocket"
)

// soundboardPlayInterval is the minimum time between plays by one user.
const soundboardPlayInterval = time.Second

var builtinSoundID = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

type soundLookup interface {
	GetByID(id string) (*soundboard.SoundboardItem, error)
}

type soundboardPlayer struct {
	sounds   soundLookup
	mu       sync.Mutex
	lastPlay map[string]time.Time
}

// SetSoundboard enables soundboard_play events backed by stored sounds.
func (h *WebSocketHandler) SetSoundboard(sounds soundLookup) {
	h.soundboard = &soundboardPlayer{sounds: sounds, lastPlay: make(map[string]time.Time)}
}

func (p *soundboardPlayer) allow(userID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if last, ok := p.lastPlay[userID]; ok && now.Sub(last) < soundboardPlayInterval {
		return false
	}
	p.lastPlay[userID] = now
	return true
}

// handleSoundboardPlay relays a sound to the sender's voice channel. The sound
// is resolved on the server; any URL or name sent by the client is ignored.
func (h *WebSocketHandler) handleSoundboardPlay(client *websocket.Client, raw json.RawMessage, channelIDFromMsg string) {
	if h.soundboard == nil {
		return
	}
	var req struct {
		SoundID   string `json:"soundId"`
		ChannelID string `json:"channelId"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return
	}
	if req.ChannelID == "" {
		req.ChannelID = channelIDFromMsg
	}
	inChannel := false
	for _, ch := range h.voiceHandler.GetUserChannels(client.UserID) {
		if ch == req.ChannelID {
			inChannel = true
			break
		}
	}
	if !inChannel || !h.soundboard.allow(client.UserID) {
		return
	}

	event := map[string]interface{}{
		"soundId":   req.SoundID,
		"channelId": req.ChannelID,
		"userId":    client.UserID,
		"username":  client.Username,
	}
	if strings.HasPrefix(req.SoundID, "custom-") {
		item, err := h.soundboard.sounds.GetByID(req.SoundID)
		if err != nil || item == nil {
			return
		}
		event["soundName"] = item.Name
		event["soundUrl"] = item.CustomURL
	} else if !builtinSoundID.MatchString(req.SoundID) {
		return
	}

	for _, participant := range h.voiceHandler.GetManager().GetParticipants(req.ChannelID) {
		h.hub.SendToUser(participant.UserID, "soundboard_play", event)
	}
}

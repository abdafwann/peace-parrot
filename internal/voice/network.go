package voice

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/pion/webrtc/v4"
)

// DefaultSTUNURLs are used when no STUN servers are configured.
var DefaultSTUNURLs = []string{"stun:stun.l.google.com:19302", "stun:stun1.l.google.com:19302"}

// NetworkConfig controls how clients reach the SFU's media.
type NetworkConfig struct {
	// UDPPort carries all media on one UDP port when > 0, so a container or
	// firewall only needs that port open. 0 uses ephemeral ports (LAN/dev).
	UDPPort int
	// PublicIPs replace the host's own addresses in ICE candidates. Set them
	// when the server is behind 1:1 NAT or in a container.
	PublicIPs []string
	// STUNURLs let the SFU discover its public address when PublicIPs is
	// empty.
	STUNURLs []string
}

// newWebRTCAPI builds a WebRTC API and the server-side ICE servers for cfg.
// The returned closer releases the shared UDP port, if any.
func newWebRTCAPI(cfg NetworkConfig) (*webrtc.API, []webrtc.ICEServer, io.Closer, error) {
	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		return nil, nil, nil, fmt.Errorf("register codecs: %w", err)
	}
	var settings webrtc.SettingEngine
	var closer io.Closer
	if cfg.UDPPort > 0 {
		conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: cfg.UDPPort})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("listen on voice UDP port %d: %w", cfg.UDPPort, err)
		}
		mux := webrtc.NewICEUDPMux(nil, conn)
		settings.SetICEUDPMux(mux)
		closer = mux
	}
	var iceServers []webrtc.ICEServer
	if len(cfg.PublicIPs) > 0 {
		for _, ip := range cfg.PublicIPs {
			if net.ParseIP(ip) == nil {
				if closer != nil {
					_ = closer.Close()
				}
				return nil, nil, nil, fmt.Errorf("invalid public IP %q", ip)
			}
		}
		if err := settings.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			External:        cfg.PublicIPs,
			AsCandidateType: webrtc.ICECandidateTypeHost,
			Mode:            webrtc.ICEAddressRewriteReplace,
		}); err != nil {
			if closer != nil {
				_ = closer.Close()
			}
			return nil, nil, nil, fmt.Errorf("public IPs: %w", err)
		}
	} else if len(cfg.STUNURLs) > 0 {
		iceServers = []webrtc.ICEServer{{URLs: cfg.STUNURLs}}
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(mediaEngine), webrtc.WithSettingEngine(settings))
	return api, iceServers, closer, nil
}

// ICEServer is an ICE server entry as browsers expect it.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// TURNConfig describes a TURN server using coturn's shared-secret
// ("use-auth-secret") authentication.
type TURNConfig struct {
	URLs   []string
	Secret string
	TTL    time.Duration
}

// ClientICEServers returns the ICE servers a client should use. TURN
// credentials are short-lived and derived from the shared secret, so no
// long-term TURN password is ever given to clients.
func ClientICEServers(stunURLs []string, turn TURNConfig, userID string, now time.Time) []ICEServer {
	var servers []ICEServer
	if len(stunURLs) > 0 {
		servers = append(servers, ICEServer{URLs: stunURLs})
	}
	if len(turn.URLs) > 0 && turn.Secret != "" {
		ttl := turn.TTL
		if ttl <= 0 {
			ttl = 12 * time.Hour
		}
		username := strconv.FormatInt(now.Add(ttl).Unix(), 10) + ":" + userID
		mac := hmac.New(sha1.New, []byte(turn.Secret))
		mac.Write([]byte(username))
		servers = append(servers, ICEServer{
			URLs:       turn.URLs,
			Username:   username,
			Credential: base64.StdEncoding.EncodeToString(mac.Sum(nil)),
		})
	}
	return servers
}

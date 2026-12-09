package voice

import (
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func freeUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	_ = conn.Close()
	return port
}

// candidateAddr returns the address and port fields of an ICE candidate line.
func candidateAddr(c string) (string, string) {
	f := strings.Fields(strings.TrimPrefix(c, "a="))
	if len(f) < 6 {
		return "", ""
	}
	return f[4], f[5]
}

func TestSFUUsesOneUDPPortAndAdvertisesPublicIP(t *testing.T) {
	port := freeUDPPort(t)
	h := NewHandler(nil, nil)
	h.SetMuteChecker(&atomicMuteStatus{})
	h.SetBanChecker(fixedBanStatus(false))
	if err := h.GetSFU().Configure(NetworkConfig{UDPPort: port, PublicIPs: []string{"127.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var serverCandidates []string
	trickled := make(chan WebRTCICEPayload, 100)
	room := h.GetSFU().GetOrCreateRoom("room", func(_ []string, event string, value interface{}) {
		if event == "webrtc_ice" {
			ice := value.(WebRTCICEPayload)
			mu.Lock()
			serverCandidates = append(serverCandidates, ice.Candidate)
			mu.Unlock()
			trickled <- ice
		}
	})
	t.Cleanup(room.Close)

	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	connected := make(chan struct{})
	var once sync.Once
	pc.OnICEConnectionStateChange(func(s webrtc.ICEConnectionState) {
		if s == webrtc.ICEConnectionStateConnected {
			once.Do(func() { close(connected) })
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	answer, err := room.HandleOffer("user", pc.LocalDescription().SDP)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.SetRemoteDescription(*answer); err != nil {
		t.Fatal(err)
	}
	go func() {
		for ice := range trickled {
			mid, index := ice.SDPMid, uint16(ice.SDPMLineIndex)
			_ = pc.AddICECandidate(webrtc.ICECandidateInit{Candidate: ice.Candidate, SDPMid: &mid, SDPMLineIndex: &index})
		}
	}()
	select {
	case <-connected:
	case <-time.After(10 * time.Second):
		t.Fatal("client never connected through the configured UDP port")
	}

	for _, line := range strings.Split(answer.SDP, "\n") {
		if strings.HasPrefix(line, "a=candidate:") {
			mu.Lock()
			serverCandidates = append(serverCandidates, strings.TrimSpace(line))
			mu.Unlock()
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(serverCandidates) == 0 {
		t.Fatal("server advertised no candidates")
	}
	for _, c := range serverCandidates {
		if !strings.Contains(c, " udp ") && !strings.Contains(c, " UDP ") {
			continue
		}
		addr, p := candidateAddr(c)
		if p != strconv.Itoa(port) {
			t.Errorf("candidate %q uses port %s, want %d", c, p, port)
		}
		// IPv4 host addresses are replaced; IPv6 ones are kept as they are.
		if ip := net.ParseIP(addr); ip != nil && ip.To4() != nil && addr != "127.0.0.1" {
			t.Errorf("candidate %q advertises private IPv4 %s", c, addr)
		}
	}
}

func TestConfigureRejectsBadPublicIP(t *testing.T) {
	if err := NewSFUEngine().Configure(NetworkConfig{PublicIPs: []string{"example.com"}}); err == nil {
		t.Fatal("accepted a hostname as public IP")
	}
}

func TestClientICEServersIssueShortLivedTURNCredentials(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	servers := ClientICEServers([]string{"stun:s"}, TURNConfig{URLs: []string{"turn:t:3478"}, Secret: "shared-secret", TTL: time.Hour}, "user-1", now)
	if len(servers) != 2 || servers[1].Username != "1003600:user-1" || servers[1].Credential == "" {
		t.Fatalf("servers = %+v", servers)
	}
	// Known value: base64(HMAC-SHA1("shared-secret", "1003600:user-1")), the
	// coturn use-auth-secret scheme.
	if got, want := servers[1].Credential, "7/W5IvNf40b3UQSsju9ZKtHphFA="; got != want {
		t.Fatalf("credential = %q, want %q", got, want)
	}
	if got := ClientICEServers(nil, TURNConfig{URLs: []string{"turn:t"}}, "u", now); len(got) != 0 {
		t.Fatalf("TURN without a secret was offered: %+v", got)
	}
}

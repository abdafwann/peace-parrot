package config

import "testing"

func TestDefaultOriginsIncludeTauriWindows(t *testing.T) {
	t.Setenv("CORS_ALLOWED_ORIGINS", "")
	cfg := Load()
	for _, origin := range cfg.Server.AllowedOrigins {
		if origin == "http://tauri.localhost" {
			return
		}
	}
	t.Fatal("default origins exclude the Tauri v2 Windows origin")
}

func TestSessionTTLMustBeReasonable(t *testing.T) {
	for _, days := range []int{0, -1, 366} {
		cfg := &Config{Session: SessionConfig{TTLDays: days}}
		if err := cfg.Validate(); err == nil {
			t.Fatalf("accepted session TTL of %d days", days)
		}
	}
	if err := (&Config{Session: SessionConfig{TTLDays: 7}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyJWTExpiryStillSetsSessionTTL(t *testing.T) {
	t.Setenv("SESSION_TTL_DAYS", "")
	t.Setenv("JWT_EXPIRY_DAYS", "3")
	if got := Load().Session.TTLDays; got != 3 {
		t.Fatalf("TTLDays = %d, want 3", got)
	}
}

func TestTURNRequiresSecret(t *testing.T) {
	cfg := &Config{Session: SessionConfig{TTLDays: 7}, Voice: VoiceConfig{TURNURLs: []string{"turn:example.com:3478"}}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted TURN without a secret")
	}
	cfg.Voice.TURNSecret = "0123456789abcdef"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestAdminSetupTokenMustBeURLSafe(t *testing.T) {
	for token, ok := range map[string]bool{
		"":                          true,
		"my-long-setup_token-2026":  true,
		"short":                     false,
		"has space in the token 12": false,
		"slash/in/the/token/123456": false,
	} {
		cfg := &Config{Session: SessionConfig{TTLDays: 7}, Server: ServerConfig{AdminSetupToken: token}}
		if err := cfg.Validate(); (err == nil) != ok {
			t.Errorf("token %q: err=%v, want ok=%v", token, err, ok)
		}
	}
}

func TestTrustedProxiesMustParse(t *testing.T) {
	for _, entries := range [][]string{{"10.0.0.1"}, {"10.0.0.0/8", "fd00::/8"}, {"none"}, {"::1"}} {
		cfg := &Config{Session: SessionConfig{TTLDays: 7}}
		cfg.Server.TrustedProxies = entries
		if err := cfg.Validate(); err != nil {
			t.Errorf("%v rejected: %v", entries, err)
		}
	}
	for _, entries := range [][]string{{"proxy.local"}, {"10.0.0.0/99"}, {"none", "10.0.0.1"}} {
		cfg := &Config{Session: SessionConfig{TTLDays: 7}}
		cfg.Server.TrustedProxies = entries
		if err := cfg.Validate(); err == nil {
			t.Errorf("%v accepted", entries)
		}
	}
}

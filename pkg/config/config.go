package config

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Config holds all application configuration
type Config struct {
	Server   ServerConfig
	Database DatabaseConfig
	Session  SessionConfig
	Voice    VoiceConfig
}

// ServerConfig holds HTTP server settings
type ServerConfig struct {
	Port string
	// AdminSetupToken is required to register the first (admin) account.
	// Empty means one is generated at startup and printed to the log.
	AdminSetupToken string
	ReadTimeout     int // seconds
	WriteTimeout    int // seconds
	AllowedOrigins  []string
	// TrustedProxies lists the addresses (IPs or CIDRs) whose
	// X-Forwarded-For header is believed. Empty trusts loopback and private
	// networks; "none" trusts nobody (the server faces clients directly).
	TrustedProxies []string
}

// DatabaseConfig holds database connection settings
type DatabaseConfig struct {
	Path          string
	MigrationsDir string
}

// VoiceConfig holds how clients reach voice media.
type VoiceConfig struct {
	UDPPort    int      // one UDP port for all SFU media; 0 = ephemeral ports
	PublicIPs  []string // addresses advertised to clients (1:1 NAT, containers)
	STUNURLs   []string
	TURNURLs   []string
	TURNSecret string // coturn static-auth-secret
}

// SessionConfig holds login session settings
type SessionConfig struct {
	TTLDays int
}

// loadDotEnv loads environment variables from a .env file if it exists
func loadDotEnv(filename string) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return
	}

	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			key := strings.TrimSpace(parts[0])
			val := strings.TrimSpace(parts[1])
			val = strings.Trim(val, `"'`)
			if key != "" && os.Getenv(key) == "" {
				_ = os.Setenv(key, val)
			}
		}
	}
}

// Load reads configuration from environment variables (loading .env if present)
func Load() *Config {
	loadDotEnv(".env")

	corsEnv := getEnv("CORS_ALLOWED_ORIGINS", "")
	var allowedOrigins []string
	if corsEnv != "" {
		for _, o := range strings.Split(corsEnv, ",") {
			o = strings.TrimSpace(o)
			if o != "" {
				allowedOrigins = append(allowedOrigins, o)
			}
		}
	}
	if len(allowedOrigins) == 0 {
		allowedOrigins = []string{
			"http://localhost:1420",
			"http://localhost:5173",
			"http://localhost:8080",
			"http://127.0.0.1:1420",
			"http://127.0.0.1:5173",
			"http://127.0.0.1:8080",
			"tauri://localhost",
			"http://tauri.localhost",
			"https://tauri.localhost",
		}
	}

	return &Config{
		Server: ServerConfig{
			Port:            getEnv("SERVER_PORT", "8080"),
			AdminSetupToken: os.Getenv("ADMIN_SETUP_TOKEN"),
			ReadTimeout:     getEnvInt("SERVER_READ_TIMEOUT", 30),
			WriteTimeout:    getEnvInt("SERVER_WRITE_TIMEOUT", 30),
			AllowedOrigins:  allowedOrigins,
			TrustedProxies:  getEnvList("TRUSTED_PROXIES"),
		},
		Database: DatabaseConfig{
			Path:          getEnv("DB_PATH", "./peace-parrot.db"),
			MigrationsDir: getEnv("MIGRATIONS_PATH", "./migrations"),
		},
		Voice: VoiceConfig{
			UDPPort:    getEnvInt("VOICE_UDP_PORT", 0),
			PublicIPs:  getEnvList("VOICE_PUBLIC_IPS"),
			STUNURLs:   getEnvList("VOICE_STUN_URLS"),
			TURNURLs:   getEnvList("TURN_URLS"),
			TURNSecret: os.Getenv("TURN_SECRET"),
		},
		Session: SessionConfig{
			// JWT_EXPIRY_DAYS is the pre-session name of this setting.
			TTLDays: getEnvInt("SESSION_TTL_DAYS", getEnvInt("JWT_EXPIRY_DAYS", 7)),
		},
	}
}

var setupTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

// Validate ensures runtime prerequisites are satisfied before server startup
func (c *Config) Validate() error {
	if c.Session.TTLDays < 1 || c.Session.TTLDays > 365 {
		return fmt.Errorf("SESSION_TTL_DAYS must be between 1 and 365")
	}
	if t := c.Server.AdminSetupToken; t != "" && !setupTokenPattern.MatchString(t) {
		return fmt.Errorf("ADMIN_SETUP_TOKEN must be 16-128 characters of letters, digits, '-' or '_'")
	}
	if _, err := ParseTrustedProxies(c.Server.TrustedProxies); err != nil {
		return err
	}
	if c.Voice.UDPPort < 0 || c.Voice.UDPPort > 65535 {
		return fmt.Errorf("VOICE_UDP_PORT must be between 0 and 65535")
	}
	if len(c.Voice.TURNURLs) > 0 && len(c.Voice.TURNSecret) < 16 {
		return fmt.Errorf("TURN_URLS requires a TURN_SECRET of at least 16 characters")
	}
	return nil
}

// getEnv returns environment variable or default value
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getEnvList returns a comma-separated environment variable as a list.
func getEnvList(key string) []string {
	var out []string
	for _, v := range strings.Split(os.Getenv(key), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// getEnvInt returns environment variable as int or default value
func getEnvInt(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		if intVal, err := strconv.Atoi(value); err == nil {
			return intVal
		}
	}
	return defaultValue
}

// ParseTrustedProxies turns TRUSTED_PROXIES entries into networks. A nil
// result with no error means the default policy; an empty non-nil slice means
// no proxy is trusted.
func ParseTrustedProxies(entries []string) ([]*net.IPNet, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	if len(entries) == 1 && strings.EqualFold(entries[0], "none") {
		return []*net.IPNet{}, nil
	}
	nets := make([]*net.IPNet, 0, len(entries))
	for _, entry := range entries {
		if !strings.Contains(entry, "/") {
			ip := net.ParseIP(entry)
			if ip == nil {
				return nil, fmt.Errorf("TRUSTED_PROXIES: %q is not an IP address or CIDR", entry)
			}
			bits := 128
			if ip.To4() != nil {
				ip, bits = ip.To4(), 32
			}
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, network, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXIES: %q is not an IP address or CIDR", entry)
		}
		nets = append(nets, network)
	}
	return nets, nil
}

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abdafwann/peace-parrot/pkg/config"
	"github.com/labstack/echo/v4"
)

func TestClientIPCannotBeSpoofedByDirectClients(t *testing.T) {
	e := newEcho(&config.Config{})
	e.GET("/ip", func(c echo.Context) error { return c.String(http.StatusOK, c.RealIP()) })

	cases := []struct {
		name, remote, xff, want string
	}{
		{"direct client spoofing", "203.0.113.7:5000", "1.2.3.4", "203.0.113.7"},
		{"nginx appends real client", "127.0.0.1:5000", "1.2.3.4, 198.51.100.9", "198.51.100.9"},
		{"caddy on docker network", "172.18.0.2:5000", "198.51.100.9", "198.51.100.9"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/ip", nil)
		req.RemoteAddr = tc.remote
		req.Header.Set(echo.HeaderXForwardedFor, tc.xff)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if got := rec.Body.String(); got != tc.want {
			t.Errorf("%s: RealIP = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestOversizedBodiesAreRejected(t *testing.T) {
	e := newEcho(&config.Config{})
	e.POST("/echo", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewReader(make([]byte, 13<<20)))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
}

func TestTrustedProxiesNarrowWhoMaySetClientIP(t *testing.T) {
	cases := []struct {
		name, trusted, remote, xff, want string
	}{
		{"listed proxy is believed", "10.0.0.5", "10.0.0.5:5000", "198.51.100.9", "198.51.100.9"},
		{"listed CIDR is believed", "10.0.0.0/24", "10.0.0.77:5000", "198.51.100.9", "198.51.100.9"},
		{"other private peer is not", "10.0.0.5", "172.18.0.9:5000", "1.2.3.4", "172.18.0.9"},
		{"loopback is not implied", "10.0.0.5", "127.0.0.1:5000", "1.2.3.4", "127.0.0.1"},
		{"none trusts nobody", "none", "127.0.0.1:5000", "1.2.3.4", "127.0.0.1"},
		{"spoofed hop before proxy is skipped", "10.0.0.5", "10.0.0.5:5000", "6.6.6.6, 198.51.100.9", "198.51.100.9"},
	}
	for _, tc := range cases {
		cfg := &config.Config{Session: config.SessionConfig{TTLDays: 7}}
		cfg.Server.TrustedProxies = strings.Split(tc.trusted, ",")
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		e := newEcho(cfg)
		e.GET("/ip", func(c echo.Context) error { return c.String(http.StatusOK, c.RealIP()) })
		req := httptest.NewRequest(http.MethodGet, "/ip", nil)
		req.RemoteAddr = tc.remote
		req.Header.Set(echo.HeaderXForwardedFor, tc.xff)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if got := rec.Body.String(); got != tc.want {
			t.Errorf("%s: RealIP = %q, want %q", tc.name, got, tc.want)
		}
	}
}

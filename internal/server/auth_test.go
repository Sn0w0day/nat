package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"natunnel/internal/config"
)

func testAuthConfig(ttl time.Duration) config.AuthConfig {
	return config.AuthConfig{
		AdminPassword:  "secret",
		SessionTTL:     config.Duration(ttl),
		LoginRateLimit: 0,
	}
}

func TestCookieLifecycle(t *testing.T) {
	a := NewAdminAuth(testAuthConfig(time.Hour))
	rec := httptest.NewRecorder()
	exp, err := a.IssueCookie(rec)
	if err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %d", len(cookies))
	}
	if !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie flags: %+v", cookies[0])
	}

	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookies[0])
	gotExp, ok := a.CheckRequest(req)
	if !ok {
		t.Fatal("cookie rejected")
	}
	if !gotExp.Equal(exp) {
		t.Fatalf("exp mismatch: %v vs %v", gotExp, exp)
	}

	tampered := *cookies[0]
	tampered.Value = tampered.Value[:len(tampered.Value)-2] + "aa"
	req2 := httptest.NewRequest("GET", "/", nil)
	req2.AddCookie(&tampered)
	if _, ok := a.CheckRequest(req2); ok {
		t.Fatal("tampered cookie accepted")
	}

	req3 := httptest.NewRequest("GET", "/", nil)
	if _, ok := a.CheckRequest(req3); ok {
		t.Fatal("missing cookie accepted")
	}
}

func TestCookieExpiry(t *testing.T) {
	a := NewAdminAuth(testAuthConfig(-time.Second))
	rec := httptest.NewRecorder()
	if _, err := a.IssueCookie(rec); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(rec.Result().Cookies()[0])
	if _, ok := a.CheckRequest(req); ok {
		t.Fatal("expired cookie accepted")
	}
}

func TestVerifyPasswordBcrypt(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a := NewAdminAuth(config.AuthConfig{
		AdminPasswordBcrypt: string(hash),
		SessionTTL:          config.Duration(time.Hour),
	})
	if !a.VerifyPassword("pw") {
		t.Fatal("bcrypt verify failed")
	}
	if a.VerifyPassword("wrong") {
		t.Fatal("bcrypt accepted wrong password")
	}
}

func TestRateLimiter(t *testing.T) {
	rl := newRateLimiter(2, time.Minute)
	if !rl.Allow("ip") || !rl.Allow("ip") {
		t.Fatal("expected first two allowed")
	}
	if rl.Allow("ip") {
		t.Fatal("expected rate limited")
	}
	if !rl.Allow("other") {
		t.Fatal("expected other key allowed")
	}
	if !newRateLimiter(0, time.Minute).Allow("ip") {
		t.Fatal("expected disabled limiter to allow")
	}
}

func TestRateLimiterBlockedRecord(t *testing.T) {
	rl := newRateLimiter(2, time.Minute)
	if rl.Blocked("ip") {
		t.Fatal("unexpectedly blocked")
	}
	rl.Record("ip")
	if rl.Blocked("ip") {
		t.Fatal("unexpectedly blocked after one record")
	}
	rl.Record("ip")
	if !rl.Blocked("ip") {
		t.Fatal("expected blocked after reaching limit")
	}
	if rl.Blocked("other") {
		t.Fatal("other key should not be blocked")
	}
	if newRateLimiter(0, time.Minute).Blocked("ip") {
		t.Fatal("disabled limiter should never block")
	}
}

func TestClientIPTrustProxy(t *testing.T) {
	trusted := NewAdminAuth(config.AuthConfig{
		AdminPassword: "secret",
		SessionTTL:    config.Duration(time.Hour),
		TrustProxy:    true,
	})
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.5, 10.0.0.2")
	if ip := trusted.ClientIP(req); ip != "203.0.113.5" {
		t.Fatalf("trusted proxy ip = %q", ip)
	}
	untrusted := NewAdminAuth(testAuthConfig(time.Hour))
	if ip := untrusted.ClientIP(req); ip != "10.0.0.1" {
		t.Fatalf("untrusted proxy ip = %q", ip)
	}
}

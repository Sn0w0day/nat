package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"natunnel/internal/config"
)

const cookieName = "nf_admin"

type AdminAuth struct {
	passwordPlain  string
	passwordBcrypt string
	secret         []byte
	sessionTTL     time.Duration
	cookieSecure   bool
	trustProxy     bool
	limiter        *rateLimiter
	hashMu         sync.RWMutex
	dynamicHash    string
}

func NewAdminAuth(cfg config.AuthConfig) *AdminAuth {
	secret := []byte(cfg.SessionSecret)
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			panic(err)
		}
	}
	return &AdminAuth{
		passwordPlain:  cfg.AdminPassword,
		passwordBcrypt: cfg.AdminPasswordBcrypt,
		secret:         secret,
		sessionTTL:     cfg.SessionTTL.Std(),
		cookieSecure:   cfg.CookieSecure,
		trustProxy:     cfg.TrustProxy,
		limiter:        newRateLimiter(cfg.LoginRateLimit, time.Minute),
	}
}

// ClientIP returns the client address for rate limiting. With trust_proxy
// enabled the first X-Forwarded-For entry is used, for deployments behind a
// reverse proxy.
func (a *AdminAuth) ClientIP(r *http.Request) string {
	if a.trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if i := strings.IndexByte(xff, ','); i >= 0 {
				xff = xff[:i]
			}
			if ip := strings.TrimSpace(xff); ip != "" {
				return ip
			}
		}
	}
	return hostOfAddr(r.RemoteAddr)
}

func hostOfAddr(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// SetPasswordHash installs a bcrypt hash that takes precedence over the
// password configured in server.yaml. It is used for passwords changed from the
// dashboard.
func (a *AdminAuth) SetPasswordHash(hash string) {
	a.hashMu.Lock()
	a.dynamicHash = hash
	a.hashMu.Unlock()
}

func (a *AdminAuth) PasswordHash() string {
	a.hashMu.RLock()
	defer a.hashMu.RUnlock()
	return a.dynamicHash
}

func (a *AdminAuth) VerifyPassword(pw string) bool {
	a.hashMu.RLock()
	hash := a.dynamicHash
	a.hashMu.RUnlock()
	if hash != "" {
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
	}
	if a.passwordBcrypt != "" {
		return bcrypt.CompareHashAndPassword([]byte(a.passwordBcrypt), []byte(pw)) == nil
	}
	ph := sha256.Sum256([]byte(pw))
	eh := sha256.Sum256([]byte(a.passwordPlain))
	return hmac.Equal(ph[:], eh[:])
}

func HashPassword(pw string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

type cookiePayload struct {
	Expires int64  `json:"exp"`
	Issued  int64  `json:"iat"`
	Nonce   string `json:"nonce"`
}

func (a *AdminAuth) IssueCookie(w http.ResponseWriter) (time.Time, error) {
	now := time.Now()
	exp := now.Add(a.sessionTTL).Truncate(time.Second)
	var nonceB [8]byte
	if _, err := rand.Read(nonceB[:]); err != nil {
		return time.Time{}, err
	}
	payload, err := json.Marshal(cookiePayload{
		Expires: exp.Unix(),
		Issued:  now.Unix(),
		Nonce:   hex.EncodeToString(nonceB[:]),
	})
	if err != nil {
		return time.Time{}, err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payloadB64))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "v1." + payloadB64 + "." + sig,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   a.cookieSecure,
		MaxAge:   int(a.sessionTTL.Seconds()),
	})
	return exp, nil
}

func (a *AdminAuth) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   a.cookieSecure,
		MaxAge:   -1,
	})
}

func (a *AdminAuth) CheckRequest(r *http.Request) (time.Time, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return time.Time{}, false
	}
	return a.verifyCookieValue(c.Value)
}

func (a *AdminAuth) verifyCookieValue(value string) (time.Time, bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return time.Time{}, false
	}
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, false
	}
	var p cookiePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return time.Time{}, false
	}
	exp := time.Unix(p.Expires, 0)
	if time.Now().After(exp) {
		return time.Time{}, false
	}
	return exp, true
}

type rateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]*rateEntry
}

type rateEntry struct {
	count int
	start time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{limit: limit, window: window, entries: make(map[string]*rateEntry)}
}

func (rl *rateLimiter) Allow(key string) bool {
	if rl.limit <= 0 {
		return true
	}
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	e, ok := rl.entries[key]
	if !ok || now.Sub(e.start) >= rl.window {
		rl.entries[key] = &rateEntry{count: 1, start: now}
		return true
	}
	if e.count >= rl.limit {
		return false
	}
	e.count++
	return true
}

// Blocked reports whether key reached the limit, without recording an attempt.
func (rl *rateLimiter) Blocked(key string) bool {
	if rl.limit <= 0 {
		return false
	}
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	e, ok := rl.entries[key]
	if !ok || now.Sub(e.start) >= rl.window {
		return false
	}
	return e.count >= rl.limit
}

// Record counts one attempt for key.
func (rl *rateLimiter) Record(key string) {
	if rl.limit <= 0 {
		return
	}
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	e, ok := rl.entries[key]
	if !ok || now.Sub(e.start) >= rl.window {
		if len(rl.entries) >= 4096 {
			for k, entry := range rl.entries {
				if now.Sub(entry.start) >= rl.window {
					delete(rl.entries, k)
				}
			}
		}
		rl.entries[key] = &rateEntry{count: 1, start: now}
		return
	}
	e.count++
}

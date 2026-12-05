package upload

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TokenStore validates static and short-lived ephemeral bearer tokens for upload endpoints.
type TokenStore struct {
	mu          sync.Mutex
	staticToken string
	ttl         time.Duration
	ephemeral   map[string]time.Time
}

// NewTokenStore creates a TokenStore with an optional static token and ephemeral token TTL.
func NewTokenStore(staticToken string, ttl time.Duration) *TokenStore {
	return &TokenStore{
		staticToken: staticToken,
		ttl:         ttl,
		ephemeral:   make(map[string]time.Time),
	}
}

// IssueEphemeralToken generates a 32-byte URL-safe random token and stores it with the configured TTL.
func (s *TokenStore) IssueEphemeralToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(buf)

	now := time.Now()
	s.mu.Lock()
	s.pruneExpiredLocked(now)
	s.ephemeral[tok] = now.Add(s.ttl)
	s.mu.Unlock()

	return tok, nil
}

// Validate checks whether token matches the configured static token or an active ephemeral token.
// It is fail-closed: an empty token always returns false, and an empty staticToken only allows
// matching active ephemeral tokens.
func (s *TokenStore) Validate(token string) bool {
	if token == "" {
		return false
	}

	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneExpiredLocked(now)

	matched := false
	if s.staticToken != "" && constantTimeEqual(token, s.staticToken) {
		matched = true
	}
	for tok := range s.ephemeral {
		if constantTimeEqual(token, tok) {
			matched = true
		}
	}
	return matched
}

// Middleware enforces token authentication from Authorization: Bearer <token> or ?t=<token>.
func (s *TokenStore) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := extractToken(r)
		if !s.Validate(token) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *TokenStore) pruneExpiredLocked(now time.Time) {
	for tok, exp := range s.ephemeral {
		if !now.Before(exp) {
			delete(s.ephemeral, tok)
		}
	}
}

func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func extractToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if len(auth) >= 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if tok := strings.TrimSpace(auth[7:]); tok != "" {
			return tok
		}
	}
	return r.URL.Query().Get("t")
}

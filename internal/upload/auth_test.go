package upload

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTokenStoreStaticAndEphemeral(t *testing.T) {
	store := NewTokenStore("static-pin", 50*time.Millisecond)
	if !store.Validate("static-pin") {
		t.Fatal("expected static token to validate")
	}
	if store.Validate("wrong") {
		t.Fatal("expected wrong token to fail")
	}

	tok, err := store.IssueEphemeralToken()
	if err != nil || len(tok) < 20 {
		t.Fatalf("IssueEphemeralToken = (%q, %v)", tok, err)
	}
	if !store.Validate(tok) {
		t.Fatal("expected fresh ephemeral token to validate")
	}
	time.Sleep(70 * time.Millisecond)
	if store.Validate(tok) {
		t.Fatal("expected expired ephemeral token to fail")
	}
}

func TestTokenStoreFailClosedWhenNoStaticToken(t *testing.T) {
	store := NewTokenStore("", time.Minute)
	if store.Validate("") {
		t.Fatal("empty token must never validate")
	}
	if store.Validate("anything") {
		t.Fatal("arbitrary token must fail when staticToken is empty and no ephemeral tokens exist")
	}
	h := store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/uploads/123", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestMiddlewareBearerAndQuery(t *testing.T) {
	store := NewTokenStore("static-secret", time.Minute)
	ephem, err := store.IssueEphemeralToken()
	if err != nil {
		t.Fatalf("IssueEphemeralToken failed: %v", err)
	}

	okHandler := store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name       string
		target     string
		authHeader string
		wantStatus int
	}{
		{
			name:       "bearer static token",
			target:     "/api/uploads",
			authHeader: "Bearer static-secret",
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "case-insensitive bearer ephemeral token",
			target:     "/api/uploads",
			authHeader: "bearer " + ephem,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "query param fallback",
			target:     "/api/uploads?t=" + ephem,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "wrong bearer token",
			target:     "/api/uploads",
			authHeader: "Bearer nope",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "missing token",
			target:     "/api/uploads",
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			okHandler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusUnauthorized {
				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("expected JSON error body, got %q: %v", rec.Body.String(), err)
				}
				if body["error"] != "unauthorized" {
					t.Fatalf("error = %q, want unauthorized", body["error"])
				}
			}
		})
	}
}

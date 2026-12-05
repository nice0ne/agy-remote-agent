# VPS Workflow & Resumable Large File Upload Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add an embedded, resumable chunked HTTP upload server (`internal/upload`) and `/upload` Telegram integration to `agy-telegram` so ~200 MB+ coding files can be uploaded reliably from a smartphone behind Cloudflare Tunnel / Tailscale.

**Architecture:** `agy-telegram` spawns an optional `net/http` server bound to `127.0.0.1:8080` sharing the main `context.Context`. Uploads use 5 MB chunks (`POST` init, `GET` offset check, `PATCH` chunk append, `DELETE` cancel) streamed directly to `<upload.dir>/.partial/`, atomically renamed on completion, and announced to `allowed_user_id` on Telegram.

**Tech Stack:** Go 1.27 (`net/http`, `embed`, `crypto/subtle`, `sync`, `os`), `gopkg.in/yaml.v3`, `github.com/go-telegram-bot-api/telegram-bot-api/v5`, vanilla HTML/CSS/JS.

**Spec:** [2026-12-05-vps-resumable-upload-design.md](file:///E:/VIBE-CODE-WS/agy-remote-agent/docs/superpowers/specs/2026-12-05-vps-resumable-upload-design.md)

## Global Constraints

- Go module: `github.com/msam/agy-remote-agent` (Go `1.27.1`), zero new third-party Go or JS/Node dependencies.
- Default `upload` settings when `upload.enabled: true`: `listen_addr = "127.0.0.1:8080"`, `dir = "<temp_dir>/uploads"`, `max_file_size = 500MB`, `chunk_size = 5MB`, `token_ttl = 30m`, `partial_ttl = 24h`.
- Fail-closed auth: every `/api/uploads*` request requires a valid static `auth_token` or active `/upload` ephemeral token checked with `crypto/subtle.ConstantTimeCompare`.
- Constant memory usage: stream chunks directly to `.part` files; never buffer whole uploads in RAM.
- All tests run cleanly via `go test ./...`.

---

### Task 1: Upload Configuration & Byte-Size Parsing

**Files:**
- Modify: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `type UploadConfig struct { Enabled bool; ListenAddr string; PublicURL string; Dir string; AuthToken string; MaxFileSize int64; ChunkSize int64; TokenTTL time.Duration; PartialTTL time.Duration }`
  - `Config.Upload UploadConfig`
  - `func ParseByteSize(s string) (int64, error)`

- [ ] **Step 1: Write the failing tests in `internal/config/config_test.go`**

```go
func TestLoadUploadDefaultsAndOverrides(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yamlContent := `
telegram_bot_token: "tok"
allowed_user_id: 12345
temp_dir: "` + filepath.ToSlash(dir) + `"
upload:
  enabled: true
  public_url: "https://upload.example.com/"
  max_file_size: "250MB"
  chunk_size: "4MB"
  token_ttl: "15m"
  partial_ttl: "12h"
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UPLOAD_AUTH_TOKEN", "env-secret")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !cfg.Upload.Enabled {
		t.Fatal("expected Upload.Enabled=true")
	}
	if cfg.Upload.ListenAddr != "127.0.0.1:8080" {
		t.Fatalf("ListenAddr = %q, want 127.0.0.1:8080", cfg.Upload.ListenAddr)
	}
	if cfg.Upload.PublicURL != "https://upload.example.com" {
		t.Fatalf("PublicURL = %q, want trimmed URL", cfg.Upload.PublicURL)
	}
	if cfg.Upload.Dir != filepath.Join(dir, "uploads") {
		t.Fatalf("Dir = %q", cfg.Upload.Dir)
	}
	if cfg.Upload.AuthToken != "env-secret" {
		t.Fatalf("AuthToken = %q, want env-secret", cfg.Upload.AuthToken)
	}
	if cfg.Upload.MaxFileSize != 250*1024*1024 {
		t.Fatalf("MaxFileSize = %d", cfg.Upload.MaxFileSize)
	}
	if cfg.Upload.ChunkSize != 4*1024*1024 {
		t.Fatalf("ChunkSize = %d", cfg.Upload.ChunkSize)
	}
	if cfg.Upload.TokenTTL != 15*time.Minute {
		t.Fatalf("TokenTTL = %v", cfg.Upload.TokenTTL)
	}
	if cfg.Upload.PartialTTL != 12*time.Hour {
		t.Fatalf("PartialTTL = %v", cfg.Upload.PartialTTL)
	}
}

func TestParseByteSize(t *testing.T) {
	cases := map[string]int64{
		"500MB": 500 * 1024 * 1024,
		"2GB":   2 * 1024 * 1024 * 1024,
		"512KB": 512 * 1024,
		"1024":  1024,
	}
	for in, want := range cases {
		got, err := ParseByteSize(in)
		if err != nil || got != want {
			t.Fatalf("ParseByteSize(%q) = (%d, %v), want (%d, nil)", in, got, err, want)
		}
	}
	if _, err := ParseByteSize("0MB"); err == nil {
		t.Fatal("expected error for 0MB")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/config -run "TestLoadUploadDefaultsAndOverrides|TestParseByteSize"`
Expected: FAIL with undefined `Upload` / `ParseByteSize`.

- [ ] **Step 3: Implement `UploadConfig` and `ParseByteSize` in `internal/config/config.go`**

Add `rawUploadConfig`, `UploadConfig`, env overrides (`UPLOAD_AUTH_TOKEN`, `UPLOAD_PUBLIC_URL`, `UPLOAD_LISTEN_ADDR`), defaults (`127.0.0.1:8080`, `filepath.Join(tempDir, "uploads")`, `500*1024*1024`, `5*1024*1024`, `30*time.Minute`, `24*time.Hour`), and `ParseByteSize` supporting `B`, `KB`, `MB`, `GB` (case-insensitive, base-1024).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/config -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/config/config.go internal/config/config_test.go
git commit -m "feat(config): add upload configuration and byte-size parser"
```

---

### Task 2: Upload Auth & Ephemeral Token Store

**Files:**
- Create: `internal/upload/auth.go`
- Test: `internal/upload/auth_test.go`

**Interfaces:**
- Produces:
  - `type TokenStore struct { ... }`
  - `func NewTokenStore(staticToken string, ttl time.Duration) *TokenStore`
  - `func (s *TokenStore) IssueEphemeralToken() (string, error)`
  - `func (s *TokenStore) Validate(token string) bool`
  - `func (s *TokenStore) Middleware(next http.Handler) http.Handler`

- [ ] **Step 1: Write the failing tests in `internal/upload/auth_test.go`**

```go
package upload

import (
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
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/upload -run "TestTokenStore"`
Expected: FAIL because `internal/upload` does not exist yet.

- [ ] **Step 3: Implement `internal/upload/auth.go`**

Implement `TokenStore` with `sync.Mutex`, `crypto/rand` 32-byte base64url tokens, `subtle.ConstantTimeCompare` for static token and active ephemeral tokens, pruning expired tokens on `IssueEphemeralToken`/`Validate`, and `Middleware` extracting `Authorization: Bearer <token>` or `?t=<token>`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/upload -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/upload/auth.go internal/upload/auth_test.go
git commit -m "feat(upload): add ephemeral and static token auth store"
```

---

### Task 3: Resumable Chunked Upload Server & Storage

**Files:**
- Create: `internal/upload/server.go`
- Test: `internal/upload/server_test.go`

**Interfaces:**
- Consumes: `config.UploadConfig`, `*TokenStore`
- Produces:
  - `type CompletedFile struct { ID string; Filename string; Path string; Size int64 }`
  - `type Server struct { ... }`
  - `func NewServer(cfg config.UploadConfig, tokens *TokenStore, onComplete func(context.Context, CompletedFile)) (*Server, error)`
  - `func (s *Server) Handler() http.Handler`
  - `func (s *Server) Run(ctx context.Context) error`
  - `func (s *Server) CleanupExpiredPartials(now time.Time) error`

- [ ] **Step 1: Write the failing tests in `internal/upload/server_test.go`**

Test:
1. `POST /api/uploads` creates session, `PATCH /api/uploads/{id}` in two chunks completes file, triggers `onComplete`, and writes exact bytes to `<dir>/<timestamp>-<filename>`.
2. `PATCH` with wrong `Upload-Offset` returns `409 Conflict` with actual `offset`, and subsequent `GET /api/uploads/{id}` + `PATCH` resumes and completes cleanly.
3. `POST /api/uploads` exceeding `MaxFileSize` returns `413 Payload Too Large`; path traversal filename like `../../evil.txt` is sanitized to `evil.txt`.
4. `DELETE /api/uploads/{id}` removes `.part` and `.meta.json`.
5. `CleanupExpiredPartials` deletes `.part`/`.meta.json` older than `PartialTTL` while keeping fresh ones.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/upload -run "TestServer"`
Expected: FAIL with undefined `NewServer`.

- [ ] **Step 3: Implement `internal/upload/server.go`**

Implement `Server` with:
- `<dir>/.partial/` directory creation on `NewServer`.
- Per-upload `sync.Mutex` map so concurrent `PATCH`/`DELETE` on the same ID are serialized.
- Filename sanitizer (`filepath.Base`, replace unsafe chars with `_`, reject `.` / `..` / empty).
- `POST /api/uploads`, `GET /api/uploads/{id}`, `PATCH /api/uploads/{id}` (using `io.LimitReader(r.Body, remaining)` streamed to `os.OpenFile(..., os.O_WRONLY|os.O_APPEND)`), `DELETE /api/uploads/{id}`.
- `Run(ctx)` starting `http.Server` on `cfg.ListenAddr` + 1-hour cleanup ticker, shutting down gracefully when `ctx.Done()` fires.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/upload -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/upload/server.go internal/upload/server_test.go
git commit -m "feat(upload): implement resumable chunked upload server"
```

---

### Task 4: Embedded Mobile Web UI

**Files:**
- Create: `internal/upload/web/index.html`
- Create: `internal/upload/embed.go`
- Modify: `internal/upload/server.go` (serve `GET /` from `embed.FS`)
- Test: `internal/upload/server_test.go` (verify `GET /` returns 200 HTML)

**Interfaces:**
- Consumes: `/api/uploads` HTTP API
- Produces: `GET /` serving embedded mobile-first upload UI

- [ ] **Step 1: Write failing test for `GET /` in `internal/upload/server_test.go`**

```go
func TestServeEmbeddedUI(t *testing.T) {
	srv := newTestServer(t, 1024*1024, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "agy-telegram") {
		t.Fatal("expected embedded HTML page")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/upload -run TestServeEmbeddedUI`
Expected: FAIL with 404.

- [ ] **Step 3: Create `internal/upload/embed.go` and `internal/upload/web/index.html`, wire `GET /` in `internal/upload/server.go`**

`index.html` includes:
- Mobile viewport + clean dark UI, large file picker, token input fallback (`localStorage`), `?t=` query capture (`sessionStorage` + `history.replaceState`).
- Fingerprinted resume (`localStorage` key `agy_upload:<name>:<size>:<lastModified>`): queries `GET /api/uploads/{id}` and shows **Continue Upload** if partial exists.
- Chunk loop (`5MB` default or server `chunk_size`), `AbortController` Pause button, exponential-backoff auto-retry on network/5xx errors, `409` offset resync, Cancel (`DELETE`), live progress bar (`%`, `MB / Total MB`, `MB/s`, ETA), and final VPS path display.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/upload -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/upload/embed.go internal/upload/web/index.html internal/upload/server.go internal/upload/server_test.go
git commit -m "feat(upload): add embedded mobile-friendly resumable upload UI"
```

---

### Task 5: Telegram `/upload` Command, Completion Notifier & Main Wiring

**Files:**
- Modify: `internal/telegram/bot.go`
- Modify: `cmd/agy-telegram/main.go`
- Test: `internal/telegram/bot_test.go`

**Interfaces:**
- Consumes: `*upload.TokenStore`, `upload.CompletedFile`
- Produces:
  - `func (b *Bot) SetUploadTokens(tokens *upload.TokenStore)`
  - `func (b *Bot) FormatUploadLinkMessage(token string) string`
  - `func (b *Bot) NotifyUploadComplete(ctx context.Context, file upload.CompletedFile)`

- [ ] **Step 1: Write failing tests in `internal/telegram/bot_test.go`**

Test `FormatUploadLinkMessage`:
- With `PublicURL: "https://upload.example.com"` -> includes `https://upload.example.com/?t=<token>`.
- With empty `PublicURL` -> includes `ListenAddr` and token.
Test `FormatUploadCompleteMessage(upload.CompletedFile)` -> includes filename, formatted MB size, and full VPS path.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/telegram -run "TestFormatUpload"`
Expected: FAIL with undefined methods.

- [ ] **Step 3: Implement `/upload` command, `SetUploadTokens`, `NotifyUploadComplete` in `internal/telegram/bot.go`, and wire `upload.Server` in `cmd/agy-telegram/main.go`**

In `cmd/agy-telegram/main.go`:
- If `cfg.Upload.Enabled`, create `upload.NewTokenStore(cfg.Upload.AuthToken, cfg.Upload.TokenTTL)`, `bot.SetUploadTokens(tokens)`, `upload.NewServer(cfg.Upload, tokens, bot.NotifyUploadComplete)`, and run `uploadSrv.Run(ctx)` in a goroutine.
- In `bot.go`, add `/upload` to `/help` text and `handleCommand` switch.

- [ ] **Step 4: Run all tests to verify they pass**

Run: `go test ./...`
Expected: PASS across all packages.

- [ ] **Step 5: Commit**

```bash
git add internal/telegram/bot.go internal/telegram/bot_test.go cmd/agy-telegram/main.go
git commit -m "feat: wire /upload command, Telegram notifications, and HTTP server in main"
```

---

### Task 6: VPS Deployment Docs & Example Config

**Files:**
- Modify: `config.example.yaml`
- Modify: `README.md`

- [ ] **Step 1: Update `config.example.yaml`**

Add commented `upload:` block matching `internal/config/config.go` fields.

- [ ] **Step 2: Update `README.md`**

Add `/upload` to Telegram Commands and a **Large File Uploads (VPS + Cloudflare Tunnel / Tailscale)** section explaining how to enable `upload`, expose `127.0.0.1:8080` via `cloudflared` or `tailscale serve`, and upload 200 MB+ files from a smartphone.

- [ ] **Step 3: Run full test suite & build check**

Run: `go test ./...; go build ./cmd/agy-telegram`
Expected: PASS and clean build.

- [ ] **Step 4: Commit**

```bash
git add config.example.yaml README.md
git commit -m "docs: document upload configuration and VPS tunnel workflow"
```

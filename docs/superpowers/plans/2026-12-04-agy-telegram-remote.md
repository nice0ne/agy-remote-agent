# `agy-telegram` Remote Agent Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a cross-platform (Windows & Linux) single-binary Go service that bridges `agy acp --stdio` with a private Telegram Bot for full interactive vibe coding.

**Architecture:** A modular Go application with 5 internal packages (`config`, `history`, `acp`, `session`, `telegram`) wired together in `cmd/agy-telegram`. `acp` manages the `agy acp --stdio` child process over NDJSON JSON-RPC 2.0, `session` coordinates per-chat state and interactive permission gates, and `telegram` handles long-polling, strict user-ID whitelisting, debounced streaming edits, and inline keyboard controls.

**Tech Stack:** Go 1.27+, `gopkg.in/yaml.v3`, `github.com/go-telegram-bot-api/telegram-bot-api/v5`, `agy` CLI (`acp --stdio` & `conversations list`)

**Spec:** `docs/superpowers/specs/2026-12-04-agy-telegram-remote-design.md`

## Global Constraints

- Cross-platform (Windows & Linux), single Go binary; never hardcode `.exe` or `\` path separators (use `exec.LookPath("agy")` and `filepath` helpers).
- Single-user security: every incoming Telegram update with `UserID != AllowedUserID` must be silently dropped before any handler runs.
- `TELEGRAM_BOT_TOKEN` must never be logged or echoed in Telegram messages; `config.yaml` and `.env` must be in `.gitignore`.
- `--dangerously-skip-permissions` must never be enabled by default; tool permissions flow through `session/request_permission`.
- Telegram message length limit is 4096 characters; streaming edits must be debounced (~1.2s) and fall back to plain text on Markdown parse errors.

---

## File Structure

- `go.mod` / `go.sum` — Go module definition and dependencies
- `.gitignore` — Ignore binaries, `config.yaml`, `.env`, temp files
- `config.example.yaml` — Sample configuration template
- `internal/config/config.go` — YAML + env config loader, `agy` binary resolution, workspace validation
- `internal/config/config_test.go` — Unit tests for config loading, env overrides, and `/cd` path validation
- `internal/history/history.go` — Runner/parser for `agy conversations list`
- `internal/history/history_test.go` — Unit tests for parsing `agy conversations list` output
- `internal/acp/types.go` — JSON-RPC 2.0 & ACP request/response/notification structs
- `internal/acp/client.go` — Stdio JSON-RPC 2.0 client & `agy acp --stdio` process manager
- `internal/acp/client_test.go` — `io.Pipe`-backed unit tests for handshake, streaming, permissions, cancel, and EOF
- `internal/session/manager.go` — Per-chat session coordinator, single-turn guard, permission gate with timeout
- `internal/session/manager_test.go` — Unit tests with mock ACP client
- `internal/telegram/formatter.go` — 4096-char message chunking & Markdown/plain fallback helpers
- `internal/telegram/debouncer.go` — Debounced streaming message editor
- `internal/telegram/bot.go` — Telegram long-polling adapter, auth middleware, command/media/callback handlers
- `internal/telegram/bot_test.go` — Unit tests for auth whitelist, chunking, and debouncer
- `cmd/agy-telegram/main.go` — Binary entrypoint and graceful shutdown wiring
- `README.md` — Setup, configuration, and cross-platform build instructions

---

### Task 1: Project Scaffolding & `internal/config`

**Files:**
- Create: `go.mod`
- Create: `.gitignore`
- Create: `config.example.yaml`
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `type Workspace struct { Name string; Path string }`
  - `type Config struct { TelegramBotToken string; AllowedUserID int64; AgyPath string; DefaultMode string; DefaultModel string; PermissionTimeout time.Duration; TempDir string; Workspaces []Workspace; Models []string }`
  - `func Load(path string) (*Config, error)`
  - `func ValidateDir(path string) (string, error)`
  - `func (c *Config) FindWorkspace(name string) (Workspace, bool)`

- [ ] **Step 1: Initialize Go module, `.gitignore`, and `config.example.yaml`**

Run:
```powershell
go mod init github.com/msam/agy-remote-agent
```

Create `.gitignore`:
```gitignore
# Binaries
agy-telegram
agy-telegram.exe
*.exe

# Local secrets & runtime config
config.yaml
.env
tmp/
```

Create `config.example.yaml`:
```yaml
telegram_bot_token: "123456:ABC-DEF-your-bot-token"
allowed_user_id: 123456789
agy_path: "" # optional; defaults to 'agy' resolved via PATH
default_mode: "accept-edits" # plan | accept-edits | auto
default_model: ""
permission_timeout: "10m"
temp_dir: "" # optional; defaults to os.TempDir()/agy-telegram
models:
  - "gemini-2.5-pro"
  - "gemini-2.5-flash"
workspaces:
  - name: "agy-remote"
    path: "/path/to/agy-remote-agent"
```

- [ ] **Step 2: Write the failing test in `internal/config/config_test.go`**

```go
package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadConfigAndEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "proj")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(dir, "config.yaml")
	yamlContent := `
telegram_bot_token: "file-token"
allowed_user_id: 111
agy_path: "custom-agy"
default_mode: "plan"
permission_timeout: "5m"
workspaces:
  - name: "proj"
    path: "` + filepath.ToSlash(wsDir) + `"
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TELEGRAM_BOT_TOKEN", "env-token")
	t.Setenv("ALLOWED_USER_ID", "999")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.TelegramBotToken != "env-token" {
		t.Fatalf("expected env-token, got %q", cfg.TelegramBotToken)
	}
	if cfg.AllowedUserID != 999 {
		t.Fatalf("expected 999, got %d", cfg.AllowedUserID)
	}
	if cfg.PermissionTimeout != 5*time.Minute {
		t.Fatalf("expected 5m, got %v", cfg.PermissionTimeout)
	}
	ws, ok := cfg.FindWorkspace("proj")
	if !ok || ws.Path != filepath.Clean(wsDir) {
		t.Fatalf("unexpected workspace lookup: ok=%v ws=%+v", ok, ws)
	}
}

func TestValidateDir(t *testing.T) {
	dir := t.TempDir()
	got, err := ValidateDir(dir)
	if err != nil {
		t.Fatalf("expected valid dir, got %v", err)
	}
	if got != filepath.Clean(dir) {
		t.Fatalf("expected %q, got %q", filepath.Clean(dir), got)
	}

	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateDir(file); err == nil {
		t.Fatal("expected error for regular file")
	}
	if _, err := ValidateDir(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("expected error for missing directory")
	}
}
```

- [ ] **Step 3: Run test to verify it fails**

Run: `go test ./internal/config/...`
Expected: FAIL (package `internal/config` does not exist yet).

- [ ] **Step 4: Implement `internal/config/config.go`**

```go
package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Workspace struct {
	Name string `yaml:"name"`
	Path string `yaml:"path"`
}

type rawConfig struct {
	TelegramBotToken  string      `yaml:"telegram_bot_token"`
	AllowedUserID     int64       `yaml:"allowed_user_id"`
	AgyPath           string      `yaml:"agy_path"`
	DefaultMode       string      `yaml:"default_mode"`
	DefaultModel      string      `yaml:"default_model"`
	PermissionTimeout string      `yaml:"permission_timeout"`
	TempDir           string      `yaml:"temp_dir"`
	Models            []string    `yaml:"models"`
	Workspaces        []Workspace `yaml:"workspaces"`
}

type Config struct {
	TelegramBotToken  string
	AllowedUserID     int64
	AgyPath           string
	DefaultMode       string
	DefaultModel      string
	PermissionTimeout time.Duration
	TempDir           string
	Models            []string
	Workspaces        []Workspace
}

// Load reads YAML configuration (if path is non-empty and exists) and applies environment overrides.
func Load(path string) (*Config, error) {
	var raw rawConfig
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config %q: %w", path, err)
		}
		if err := yaml.Unmarshal(data, &raw); err != nil {
			return nil, fmt.Errorf("parse config %q: %w", path, err)
		}
	}

	if v := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")); v != "" {
		raw.TelegramBotToken = v
	}
	if v := strings.TrimSpace(os.Getenv("ALLOWED_USER_ID")); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid ALLOWED_USER_ID: %w", err)
		}
		raw.AllowedUserID = id
	}
	if v := strings.TrimSpace(os.Getenv("AGY_PATH")); v != "" {
		raw.AgyPath = v
	}

	if raw.TelegramBotToken == "" {
		return nil, errors.New("telegram_bot_token (or TELEGRAM_BOT_TOKEN) is required")
	}
	if raw.AllowedUserID == 0 {
		return nil, errors.New("allowed_user_id (or ALLOWED_USER_ID) is required")
	}

	agyPath := strings.TrimSpace(raw.AgyPath)
	if agyPath == "" {
		resolved, err := exec.LookPath("agy")
		if err == nil {
			agyPath = resolved
		} else {
			agyPath = "agy"
		}
	}

	timeout := 10 * time.Minute
	if raw.PermissionTimeout != "" {
		d, err := time.ParseDuration(raw.PermissionTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid permission_timeout: %w", err)
		}
		timeout = d
	}

	mode := strings.TrimSpace(raw.DefaultMode)
	if mode == "" {
		mode = "accept-edits"
	}

	tempDir := strings.TrimSpace(raw.TempDir)
	if tempDir == "" {
		tempDir = filepath.Join(os.TempDir(), "agy-telegram")
	}

	workspaces := make([]Workspace, 0, len(raw.Workspaces))
	for _, ws := range raw.Workspaces {
		cleaned := filepath.Clean(filepath.FromSlash(ws.Path))
		workspaces = append(workspaces, Workspace{
			Name: strings.TrimSpace(ws.Name),
			Path: cleaned,
		})
	}

	return &Config{
		TelegramBotToken:  raw.TelegramBotToken,
		AllowedUserID:     raw.AllowedUserID,
		AgyPath:           agyPath,
		DefaultMode:       mode,
		DefaultModel:      strings.TrimSpace(raw.DefaultModel),
		PermissionTimeout: timeout,
		TempDir:           tempDir,
		Models:            raw.Models,
		Workspaces:        workspaces,
	}, nil
}

// ValidateDir verifies that path exists and is a directory, returning its cleaned path.
func ValidateDir(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", errors.New("directory path cannot be empty")
	}
	cleaned := filepath.Clean(trimmed)
	info, err := os.Stat(cleaned)
	if err != nil {
		return "", fmt.Errorf("stat %q: %w", cleaned, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", cleaned)
	}
	return cleaned, nil
}

func (c *Config) FindWorkspace(name string) (Workspace, bool) {
	for _, ws := range c.Workspaces {
		if strings.EqualFold(ws.Name, strings.TrimSpace(name)) {
			return ws, true
		}
	}
	return Workspace{}, false
}
```

- [ ] **Step 5: Tidy dependencies, run tests, and commit**

Run:
```powershell
go get gopkg.in/yaml.v3
go test -v ./internal/config/...
git add go.mod go.sum .gitignore config.example.yaml internal/config/
git commit -m "feat: add config loader, workspace registry, and path validation"
```
Expected: PASS and clean commit.

---

### Task 2: `internal/history` (Conversation Lookup)

**Files:**
- Create: `internal/history/history.go`
- Test: `internal/history/history_test.go`

**Interfaces:**
- Produces:
  - `type Conversation struct { ID string; Size string; Modified string; Status string; Title string }`
  - `type Lister interface { List(ctx context.Context, limit int) ([]Conversation, error) }`
  - `type CLILister struct { AgyPath string }`
  - `func ParseConversationsOutput(output string) []Conversation`

- [ ] **Step 1: Write the failing test in `internal/history/history_test.go`**

```go
package history

import "testing"

func TestParseConversationsOutput(t *testing.T) {
	sample := `Saved conversations: 558 (total 1.93 GB)

ID                                    SIZE      MODIFIED          STATUS  TITLE
4c8f8833-4a82-4ed1-b789-d6841aed81f9  280.0 KB  2026-08-29 13:51  idle    Install Agy Plugin Repository
feb2eb54-ab7e-422e-ae5a-aa3df6a49f0e  48.0 KB   2026-08-30 06:13  idle    (untitled)

Showing 2 of 558 conversations (use --limit 0 to show all).
`
	got := ParseConversationsOutput(sample)
	if len(got) != 2 {
		t.Fatalf("expected 2 conversations, got %d", len(got))
	}
	if got[0].ID != "4c8f8833-4a82-4ed1-b789-d6841aed81f9" {
		t.Fatalf("unexpected ID: %q", got[0].ID)
	}
	if got[0].Title != "Install Agy Plugin Repository" {
		t.Fatalf("unexpected Title: %q", got[0].Title)
	}
	if got[1].Modified != "2026-08-30 06:13" || got[1].Status != "idle" {
		t.Fatalf("unexpected row 1: %+v", got[1])
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/history/...`
Expected: FAIL.

- [ ] **Step 3: Implement `internal/history/history.go`**

```go
package history

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

type Conversation struct {
	ID       string
	Size     string
	Modified string
	Status   string
	Title    string
}

type Lister interface {
	List(ctx context.Context, limit int) ([]Conversation, error)
}

type CLILister struct {
	AgyPath string
}

var convLineRe = regexp.MustCompile(`^([0-9a-fA-F-]{36})\s+(\S+\s+\S+)\s+(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2})\s+(\S+)\s+(.+)$`)

func (l *CLILister) List(ctx context.Context, limit int) ([]Conversation, error) {
	if limit <= 0 {
		limit = 10
	}
	cmd := exec.CommandContext(ctx, l.AgyPath, "conversations", "list", "--limit", strconv.Itoa(limit), "--sort", "age")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("agy conversations list: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return ParseConversationsOutput(string(out)), nil
}

func ParseConversationsOutput(output string) []Conversation {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	var result []Conversation
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		m := convLineRe.FindStringSubmatch(trimmed)
		if m == nil {
			continue
		}
		result = append(result, Conversation{
			ID:       m[1],
			Size:     strings.TrimSpace(m[2]),
			Modified: strings.TrimSpace(m[3]),
			Status:   strings.TrimSpace(m[4]),
			Title:    strings.TrimSpace(m[5]),
		})
	}
	return result
}
```

- [ ] **Step 4: Run test and commit**

Run:
```powershell
go test -v ./internal/history/...
git add internal/history/
git commit -m "feat: add conversation history parser via agy conversations list"
```
Expected: PASS.

---

### Task 3: `internal/acp` (JSON-RPC 2.0 Client & Process Lifecycle)

**Files:**
- Create: `internal/acp/types.go`
- Create: `internal/acp/client.go`
- Test: `internal/acp/client_test.go`

**Interfaces:**
- Produces:
  - `type Client interface` with `Initialize(ctx)`, `NewSession(ctx, cwd)`, `LoadSession(ctx, sessionID, cwd)`, `Prompt(ctx, sessionID, text, attachmentPaths)`, `Cancel(ctx, sessionID)`, `SetMode(ctx, sessionID, mode)`, `SetModel(ctx, sessionID, model)`, `Updates() <-chan SessionUpdate`, `PermissionRequests() <-chan PermissionRequest`, `RespondPermission(id json.RawMessage, optionID string, cancelled bool) error`, `Done() <-chan error`, `Close() error`
  - `func NewProcessClient(agyPath string, cwd string) *StdioClient`
  - `func NewPipeClient(r io.Reader, w io.WriteCloser) *StdioClient` (for deterministic testing)

- [ ] **Step 1: Write `internal/acp/types.go`**

```go
package acp

import "encoding/json"

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type InitializeParams struct {
	ProtocolVersion    int            `json:"protocolVersion"`
	ClientCapabilities map[string]any `json:"clientCapabilities"`
	ClientInfo         ClientInfo     `json:"clientInfo"`
}

type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
	URI      string `json:"uri,omitempty"`
}

type SessionUpdate struct {
	SessionID string
	Kind      string // "agent_message_chunk", "tool_call", "tool_call_update", "plan", "other"
	Text      string
	ToolTitle string
	ToolState string
	Raw       json.RawMessage
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type PermissionRequest struct {
	RPCID     json.RawMessage
	SessionID string
	Title     string
	Command   string
	Options   []PermissionOption
	Raw       json.RawMessage
}
```

- [ ] **Step 2: Write the failing test in `internal/acp/client_test.go`**

```go
package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestPipeClientInitializePromptAndPermission(t *testing.T) {
	srvR, cliW := io.Pipe()
	cliR, srvW := io.Pipe()

	client := NewPipeClient(cliR, cliW)
	defer client.Close()

	// Simulated ACP server goroutine
	go func() {
		scanner := bufio.NewScanner(srvR)
		for scanner.Scan() {
			var req rpcMessage
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				resp := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"protocolVersion":1}}` + "\n"
				_, _ = srvW.Write([]byte(resp))
			case "session/new":
				resp := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"sessionId":"sess-1"}}` + "\n"
				_, _ = srvW.Write([]byte(resp))
			case "session/prompt":
				// Send streaming update
				upd := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello "}}}}` + "\n"
				_, _ = srvW.Write([]byte(upd))
				// Send permission request
				perm := `{"jsonrpc":"2.0","id":99,"method":"session/request_permission","params":{"sessionId":"sess-1","toolCall":{"title":"Run go test"},"options":[{"optionId":"allow_once","name":"Allow","kind":"allow_once"},{"optionId":"reject_once","name":"Reject","kind":"reject_once"}]}}` + "\n"
				_, _ = srvW.Write([]byte(perm))

				// Wait for permission response
				if scanner.Scan() {
					var permResp rpcMessage
					_ = json.Unmarshal(scanner.Bytes(), &permResp)
					if !strings.Contains(string(permResp.Result), "allow_once") {
						t.Errorf("expected allow_once, got %s", string(permResp.Result))
					}
				}
				// Finish prompt
				resp := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"stopReason":"end_turn"}}` + "\n"
				_, _ = srvW.Write([]byte(resp))
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	sessID, err := client.NewSession(ctx, t.TempDir())
	if err != nil || sessID != "sess-1" {
		t.Fatalf("NewSession failed: sessID=%q err=%v", sessID, err)
	}

	promptErrCh := make(chan error, 1)
	go func() {
		promptErrCh <- client.Prompt(ctx, sessID, "hi", nil)
	}()

	select {
	case upd := <-client.Updates():
		if upd.Text != "Hello " {
			t.Fatalf("expected 'Hello ', got %q", upd.Text)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for update")
	}

	select {
	case pr := <-client.PermissionRequests():
		if pr.Title != "Run go test" || len(pr.Options) != 2 {
			t.Fatalf("unexpected permission request: %+v", pr)
		}
		if err := client.RespondPermission(pr.RPCID, "allow_once", false); err != nil {
			t.Fatalf("RespondPermission failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for permission request")
	}

	if err := <-promptErrCh; err != nil {
		t.Fatalf("Prompt failed: %v", err)
	}
}
```

- [ ] **Step 3: Run test to verify it fails**

Run: `go test ./internal/acp/...`
Expected: FAIL.

- [ ] **Step 4: Implement `internal/acp/client.go`**

```go
package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
)

type Client interface {
	Initialize(ctx context.Context) error
	NewSession(ctx context.Context, cwd string) (string, error)
	LoadSession(ctx context.Context, sessionID, cwd string) error
	Prompt(ctx context.Context, sessionID, text string, attachmentPaths []string) error
	Cancel(ctx context.Context, sessionID string) error
	SetMode(ctx context.Context, sessionID, mode string) error
	SetModel(ctx context.Context, sessionID, model string) error
	Updates() <-chan SessionUpdate
	PermissionRequests() <-chan PermissionRequest
	RespondPermission(id json.RawMessage, optionID string, cancelled bool) error
	Done() <-chan error
	Close() error
}

type StdioClient struct {
	cmd       *exec.Cmd
	r         io.Reader
	w         io.WriteCloser
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[string]chan rpcMessage
	nextID    atomic.Int64

	updates chan SessionUpdate
	perms   chan PermissionRequest
	done    chan error
	closed  atomic.Bool
}

func StartProcess(ctx context.Context, agyPath, cwd string) (*StdioClient, error) {
	cmd := exec.CommandContext(ctx, agyPath, "acp", "--stdio")
	if cwd != "" {
		cmd.Dir = cwd
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start agy acp: %w", err)
	}
	c := newClient(stdout, stdin, cmd)
	return c, nil
}

func NewPipeClient(r io.Reader, w io.WriteCloser) *StdioClient {
	return newClient(r, w, nil)
}

func newClient(r io.Reader, w io.WriteCloser, cmd *exec.Cmd) *StdioClient {
	c := &StdioClient{
		cmd:     cmd,
		r:       r,
		w:       w,
		pending: make(map[string]chan rpcMessage),
		updates: make(chan SessionUpdate, 128),
		perms:   make(chan PermissionRequest, 16),
		done:    make(chan error, 1),
	}
	go c.readLoop()
	return c
}

func (c *StdioClient) readLoop() {
	defer func() {
		var waitErr error
		if c.cmd != nil {
			waitErr = c.cmd.Wait()
		}
		c.failAllPending(errors.New("acp process closed"))
		c.done <- waitErr
		close(c.done)
	}()

	scanner := bufio.NewScanner(c.r)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		// Response to our request
		if msg.Method == "" && len(msg.ID) > 0 {
			key := string(msg.ID)
			c.pendingMu.Lock()
			ch, ok := c.pending[key]
			if ok {
				delete(c.pending, key)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}
		// Server notification or request
		switch msg.Method {
		case "session/update":
			c.handleSessionUpdate(msg.Params)
		case "session/request_permission":
			c.handlePermissionRequest(msg.ID, msg.Params)
		}
	}
}

func (c *StdioClient) handleSessionUpdate(params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string `json:"sessionUpdate"`
			Title         string `json:"title"`
			Status        string `json:"status"`
			Content       struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"update"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	upd := SessionUpdate{
		SessionID: p.SessionID,
		Kind:      p.Update.SessionUpdate,
		Text:      p.Update.Content.Text,
		ToolTitle: p.Update.Title,
		ToolState: p.Update.Status,
		Raw:       params,
	}
	select {
	case c.updates <- upd:
	default:
	}
}

func (c *StdioClient) handlePermissionRequest(id json.RawMessage, params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			Title   string `json:"title"`
			RawInput struct {
				Command string `json:"command"`
			} `json:"rawInput"`
		} `json:"toolCall"`
		Options []PermissionOption `json:"options"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	req := PermissionRequest{
		RPCID:     append(json.RawMessage(nil), id...),
		SessionID: p.SessionID,
		Title:     p.ToolCall.Title,
		Command:   p.ToolCall.RawInput.Command,
		Options:   p.Options,
		Raw:       params,
	}
	c.perms <- req
}

func (c *StdioClient) call(ctx context.Context, method string, params any, out any) error {
	idNum := c.nextID.Add(1)
	idRaw := json.RawMessage(fmt.Sprintf("%d", idNum))
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req := rpcMessage{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  paramsRaw,
	}
	ch := make(chan rpcMessage, 1)
	key := string(idRaw)
	c.pendingMu.Lock()
	c.pending[key] = ch
	c.pendingMu.Unlock()

	if err := c.writeJSON(req); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
		return err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return fmt.Errorf("acp %s error %d: %s", method, resp.Error.Code, resp.Error.Message)
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
		return ctx.Err()
	}
}

func (c *StdioClient) notify(method string, params any) error {
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.writeJSON(rpcMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  paramsRaw,
	})
}

func (c *StdioClient) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.w.Write(data)
	return err
}

func (c *StdioClient) failAllPending(err error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for k, ch := range c.pending {
		ch <- rpcMessage{Error: &rpcError{Code: -1, Message: err.Error()}}
		delete(c.pending, k)
	}
}

func (c *StdioClient) Initialize(ctx context.Context) error {
	params := InitializeParams{
		ProtocolVersion:    1,
		ClientCapabilities: map[string]any{},
		ClientInfo:         ClientInfo{Name: "agy-telegram", Version: "0.1.0"},
	}
	return c.call(ctx, "initialize", params, nil)
}

func (c *StdioClient) NewSession(ctx context.Context, cwd string) (string, error) {
	var res struct {
		SessionID string `json:"sessionId"`
	}
	params := map[string]any{"cwd": cwd, "mcpServers": []any{}}
	if err := c.call(ctx, "session/new", params, &res); err != nil {
		return "", err
	}
	return res.SessionID, nil
}

func (c *StdioClient) LoadSession(ctx context.Context, sessionID, cwd string) error {
	params := map[string]any{"sessionId": sessionID, "cwd": cwd, "mcpServers": []any{}}
	return c.call(ctx, "session/load", params, nil)
}

func (c *StdioClient) Prompt(ctx context.Context, sessionID, text string, attachmentPaths []string) error {
	blocks := make([]ContentBlock, 0, 1+len(attachmentPaths))
	if text != "" {
		blocks = append(blocks, ContentBlock{Type: "text", Text: text})
	}
	for _, p := range attachmentPaths {
		blocks = append(blocks, ContentBlock{
			Type: "resource_link",
			URI:  "file://" + filepath.ToSlash(p),
		})
	}
	params := map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	}
	return c.call(ctx, "session/prompt", params, nil)
}

func (c *StdioClient) Cancel(ctx context.Context, sessionID string) error {
	return c.notify("session/cancel", map[string]any{"sessionId": sessionID})
}

func (c *StdioClient) SetMode(ctx context.Context, sessionID, mode string) error {
	return c.call(ctx, "session/set_mode", map[string]any{"sessionId": sessionID, "modeId": mode}, nil)
}

func (c *StdioClient) SetModel(ctx context.Context, sessionID, model string) error {
	return c.call(ctx, "session/set_model", map[string]any{"sessionId": sessionID, "modelId": model}, nil)
}

func (c *StdioClient) RespondPermission(id json.RawMessage, optionID string, cancelled bool) error {
	var outcome map[string]any
	if cancelled {
		outcome = map[string]any{"outcome": "cancelled"}
	} else {
		outcome = map[string]any{"outcome": "selected", "optionId": optionID}
	}
	resp := rpcMessage{
		JSONRPC: "2.0",
		ID:      id,
	}
	resRaw, err := json.Marshal(map[string]any{"outcome": outcome})
	if err != nil {
		return err
	}
	resp.Result = resRaw
	return c.writeJSON(resp)
}

func (c *StdioClient) Updates() <-chan SessionUpdate              { return c.updates }
func (c *StdioClient) PermissionRequests() <-chan PermissionRequest { return c.perms }
func (c *StdioClient) Done() <-chan error                         { return c.done }

func (c *StdioClient) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	err := c.w.Close()
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	return err
}
```

- [ ] **Step 5: Run test and commit**

Run:
```powershell
go test -v ./internal/acp/...
git add internal/acp/
git commit -m "feat: add ACP stdio JSON-RPC 2.0 client and unit tests"
```
Expected: PASS.

---

### Task 4: `internal/session` (Session Coordinator & Permission Gate)

**Files:**
- Create: `internal/session/manager.go`
- Test: `internal/session/manager_test.go`

**Interfaces:**
- Consumes: `acp.Client`, `config.Config`
- Produces:
  - `type SessionKey struct { ChatID int64; ThreadID int }`
  - `type StreamSink interface { OnChunk(key SessionKey, text string); OnDone(key SessionKey, err error); OnPermission(key SessionKey, reqID string, req acp.PermissionRequest) }`
  - `type Manager struct { ... }`
  - `func NewManager(cfg *config.Config, clientFactory func(ctx context.Context, cwd string) (acp.Client, error), sink StreamSink) *Manager`
  - `func (m *Manager) SwitchWorkspace(key SessionKey, path string) error`
  - `func (m *Manager) NewConversation(key SessionKey)`
  - `func (m *Manager) ResumeConversation(ctx context.Context, key SessionKey, sessionID string) error`
  - `func (m *Manager) SendPrompt(ctx context.Context, key SessionKey, text string, attachments []string) error`
  - `func (m *Manager) CancelTurn(ctx context.Context, key SessionKey) error`
  - `func (m *Manager) ResolvePermission(reqID string, optionID string, cancelled bool) bool`
  - `func (m *Manager) Status(key SessionKey) StateSnapshot`

- [ ] **Step 1: Write the failing test in `internal/session/manager_test.go`**

```go
package session

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/msam/agy-remote-agent/internal/acp"
	"github.com/msam/agy-remote-agent/internal/config"
)

type fakeACP struct {
	updates chan acp.SessionUpdate
	perms   chan acp.PermissionRequest
	done    chan error
	mu      sync.Mutex
	resolved string
}

func newFakeACP() *fakeACP {
	return &fakeACP{
		updates: make(chan acp.SessionUpdate, 8),
		perms:   make(chan acp.PermissionRequest, 8),
		done:    make(chan error, 1),
	}
}

func (f *fakeACP) Initialize(context.Context) error                    { return nil }
func (f *fakeACP) NewSession(context.Context, string) (string, error)  { return "s1", nil }
func (f *fakeACP) LoadSession(context.Context, string, string) error   { return nil }
func (f *fakeACP) Cancel(context.Context, string) error                { return nil }
func (f *fakeACP) SetMode(context.Context, string, string) error       { return nil }
func (f *fakeACP) SetModel(context.Context, string, string) error      { return nil }
func (f *fakeACP) Updates() <-chan acp.SessionUpdate                   { return f.updates }
func (f *fakeACP) PermissionRequests() <-chan acp.PermissionRequest    { return f.perms }
func (f *fakeACP) Done() <-chan error                                  { return f.done }
func (f *fakeACP) Close() error                                        { return nil }
func (f *fakeACP) RespondPermission(_ json.RawMessage, opt string, _ bool) error {
	f.mu.Lock()
	f.resolved = opt
	f.mu.Unlock()
	return nil
}
func (f *fakeACP) Prompt(ctx context.Context, _ string, _ string, _ []string) error {
	f.updates <- acp.SessionUpdate{SessionID: "s1", Kind: "agent_message_chunk", Text: "ok"}
	f.perms <- acp.PermissionRequest{RPCID: json.RawMessage("1"), SessionID: "s1", Title: "Edit"}
	time.Sleep(50 * time.Millisecond)
	return nil
}

type fakeSink struct {
	mu      sync.Mutex
	chunks  []string
	permIDs []string
	doneCh  chan error
}

func (s *fakeSink) OnChunk(_ SessionKey, text string) {
	s.mu.Lock()
	s.chunks = append(s.chunks, text)
	s.mu.Unlock()
}
func (s *fakeSink) OnDone(_ SessionKey, err error) { s.doneCh <- err }
func (s *fakeSink) OnPermission(_ SessionKey, reqID string, _ acp.PermissionRequest) {
	s.mu.Lock()
	s.permIDs = append(s.permIDs, reqID)
	s.mu.Unlock()
}

func TestManagerTurnAndPermission(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		DefaultMode:       "accept-edits",
		PermissionTimeout: 2 * time.Second,
		Workspaces:        []config.Workspace{{Name: "w", Path: dir}},
	}
	fake := newFakeACP()
	sink := &fakeSink{doneCh: make(chan error, 1)}
	mgr := NewManager(cfg, func(context.Context, string) (acp.Client, error) {
		return fake, nil
	}, sink)

	key := SessionKey{ChatID: 1}
	if err := mgr.SwitchWorkspace(key, dir); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SendPrompt(context.Background(), key, "hello", nil); err != nil {
		t.Fatal(err)
	}

	// Single-turn guard
	if err := mgr.SendPrompt(context.Background(), key, "second", nil); err == nil {
		t.Fatal("expected single-turn guard error")
	}

	// Wait for permission request and resolve it
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		sink.mu.Lock()
		n := len(sink.permIDs)
		var id string
		if n > 0 {
			id = sink.permIDs[0]
		}
		sink.mu.Unlock()
		if n > 0 {
			if !mgr.ResolvePermission(id, "allow_once", false) {
				t.Fatal("expected ResolvePermission to return true")
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := <-sink.doneCh; err != nil {
		t.Fatalf("unexpected turn error: %v", err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/session/...`
Expected: FAIL.

- [ ] **Step 3: Implement `internal/session/manager.go`**

```go
package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/msam/agy-remote-agent/internal/acp"
	"github.com/msam/agy-remote-agent/internal/config"
)

type SessionKey struct {
	ChatID   int64
	ThreadID int
}

type StreamSink interface {
	OnChunk(key SessionKey, text string)
	OnDone(key SessionKey, err error)
	OnPermission(key SessionKey, reqID string, req acp.PermissionRequest)
}

type StateSnapshot struct {
	Workspace string
	SessionID string
	Mode      string
	Model     string
	Running   bool
	Connected bool
}

type chatState struct {
	workspace string
	sessionID string
	mode      string
	model     string
	running   bool
	client    acp.Client
}

type pendingPerm struct {
	ch     chan permDecision
	client acp.Client
	req    acp.PermissionRequest
}

type permDecision struct {
	optionID  string
	cancelled bool
}

type Manager struct {
	cfg           *config.Config
	clientFactory func(ctx context.Context, cwd string) (acp.Client, error)
	sink          StreamSink

	mu     sync.Mutex
	states map[SessionKey]*chatState
	perms  map[string]*pendingPerm
	seq    atomic.Int64
}

func NewManager(cfg *config.Config, clientFactory func(ctx context.Context, cwd string) (acp.Client, error), sink StreamSink) *Manager {
	return &Manager{
		cfg:           cfg,
		clientFactory: clientFactory,
		sink:          sink,
		states:        make(map[SessionKey]*chatState),
		perms:         make(map[string]*pendingPerm),
	}
}

func (m *Manager) getOrCreateLocked(key SessionKey) *chatState {
	st, ok := m.states[key]
	if !ok {
		defaultWS := ""
		if len(m.cfg.Workspaces) > 0 {
			defaultWS = m.cfg.Workspaces[0].Path
		}
		st = &chatState{
			workspace: defaultWS,
			mode:      m.cfg.DefaultMode,
			model:     m.cfg.DefaultModel,
		}
		m.states[key] = st
	}
	return st
}

func (m *Manager) ensureClientLocked(ctx context.Context, key SessionKey, st *chatState) (acp.Client, error) {
	if st.client != nil {
		return st.client, nil
	}
	client, err := m.clientFactory(ctx, st.workspace)
	if err != nil {
		return nil, err
	}
	if err := client.Initialize(ctx); err != nil {
		_ = client.Close()
		return nil, err
	}
	st.client = client
	go m.pumpEvents(key, st, client)
	return client, nil
}

func (m *Manager) pumpEvents(key SessionKey, st *chatState, client acp.Client) {
	for {
		select {
		case upd := <-client.Updates():
			switch upd.Kind {
			case "agent_message_chunk":
				if upd.Text != "" {
					m.sink.OnChunk(key, upd.Text)
				}
			case "tool_call":
				if upd.ToolTitle != "" {
					m.sink.OnChunk(key, fmt.Sprintf("\n🛠 %s\n", upd.ToolTitle))
				}
			}
		case req := <-client.PermissionRequests():
			reqID := fmt.Sprintf("p-%d", m.seq.Add(1))
			ch := make(chan permDecision, 1)
			m.mu.Lock()
			m.perms[reqID] = &pendingPerm{ch: ch, client: client, req: req}
			m.mu.Unlock()

			m.sink.OnPermission(key, reqID, req)
			go m.waitPermission(reqID, ch, client, req)
		case <-client.Done():
			m.mu.Lock()
			if st.client == client {
				st.client = nil
				st.running = false
			}
			m.mu.Unlock()
			return
		}
	}
}

func (m *Manager) waitPermission(reqID string, ch chan permDecision, client acp.Client, req acp.PermissionRequest) {
	timer := time.NewTimer(m.cfg.PermissionTimeout)
	defer timer.Stop()

	var dec permDecision
	select {
	case dec = <-ch:
	case <-timer.C:
		dec = permDecision{cancelled: true}
	}

	m.mu.Lock()
	delete(m.perms, reqID)
	m.mu.Unlock()
	_ = client.RespondPermission(req.RPCID, dec.optionID, dec.cancelled)
}

func (m *Manager) ResolvePermission(reqID, optionID string, cancelled bool) bool {
	m.mu.Lock()
	p, ok := m.perms[reqID]
	m.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case p.ch <- permDecision{optionID: optionID, cancelled: cancelled}:
		return true
	default:
		return false
	}
}

func (m *Manager) SwitchWorkspace(key SessionKey, path string) error {
	cleaned, err := config.ValidateDir(path)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.getOrCreateLocked(key)
	if st.running {
		return errors.New("a turn is currently running; use /stop first")
	}
	st.workspace = cleaned
	st.sessionID = ""
	if st.client != nil {
		_ = st.client.Close()
		st.client = nil
	}
	return nil
}

func (m *Manager) NewConversation(key SessionKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.getOrCreateLocked(key)
	if st.running {
		return errors.New("a turn is currently running; use /stop first")
	}
	st.sessionID = ""
	return nil
}

func (m *Manager) ResumeConversation(ctx context.Context, key SessionKey, sessionID string) error {
	m.mu.Lock()
	st := m.getOrCreateLocked(key)
	if st.running {
		m.mu.Unlock()
		return errors.New("a turn is currently running; use /stop first")
	}
	client, err := m.ensureClientLocked(ctx, key, st)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if err := client.LoadSession(ctx, sessionID, st.workspace); err != nil {
		return err
	}
	m.mu.Lock()
	st.sessionID = sessionID
	m.mu.Unlock()
	return nil
}

func (m *Manager) SetMode(ctx context.Context, key SessionKey, mode string) error {
	m.mu.Lock()
	st := m.getOrCreateLocked(key)
	st.mode = mode
	sid := st.sessionID
	client := st.client
	m.mu.Unlock()
	if client != nil && sid != "" {
		return client.SetMode(ctx, sid, mode)
	}
	return nil
}

func (m *Manager) SetModel(ctx context.Context, key SessionKey, model string) error {
	m.mu.Lock()
	st := m.getOrCreateLocked(key)
	st.model = model
	sid := st.sessionID
	client := st.client
	m.mu.Unlock()
	if client != nil && sid != "" {
		return client.SetModel(ctx, sid, model)
	}
	return nil
}

func (m *Manager) SendPrompt(ctx context.Context, key SessionKey, text string, attachments []string) error {
	m.mu.Lock()
	st := m.getOrCreateLocked(key)
	if st.running {
		m.mu.Unlock()
		return errors.New("a turn is already running; send /stop to cancel it first")
	}
	if st.workspace == "" {
		m.mu.Unlock()
		return errors.New("no workspace selected; use /projects or /cd <path>")
	}
	client, err := m.ensureClientLocked(ctx, key, st)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	st.running = true
	sid := st.sessionID
	mode := st.mode
	model := st.model
	ws := st.workspace
	m.mu.Unlock()

	go func() {
		var turnErr error
		defer func() {
			m.mu.Lock()
			st.running = false
			m.mu.Unlock()
			m.sink.OnDone(key, turnErr)
		}()

		if sid == "" {
			newID, err := client.NewSession(ctx, ws)
			if err != nil {
				turnErr = err
				return
			}
			sid = newID
			m.mu.Lock()
			st.sessionID = sid
			m.mu.Unlock()
			if mode != "" {
				_ = client.SetMode(ctx, sid, mode)
			}
			if model != "" {
				_ = client.SetModel(ctx, sid, model)
			}
		}
		turnErr = client.Prompt(ctx, sid, text, attachments)
	}()

	return nil
}

func (m *Manager) CancelTurn(ctx context.Context, key SessionKey) error {
	m.mu.Lock()
	st := m.getOrCreateLocked(key)
	client := st.client
	sid := st.sessionID
	m.mu.Unlock()
	if client == nil || sid == "" {
		return errors.New("no active session to cancel")
	}
	return client.Cancel(ctx, sid)
}

func (m *Manager) Status(key SessionKey) StateSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.getOrCreateLocked(key)
	return StateSnapshot{
		Workspace: st.workspace,
		SessionID: st.sessionID,
		Mode:      st.mode,
		Model:     st.model,
		Running:   st.running,
		Connected: st.client != nil,
	}
}
```

- [ ] **Step 4: Run test and commit**

Run:
```powershell
go test -v ./internal/session/...
git add internal/session/
git commit -m "feat: add session coordinator with single-turn guard and permission gate"
```
Expected: PASS.

---

### Task 5: `internal/telegram` (Formatter, Debouncer & Bot Adapter)

**Files:**
- Create: `internal/telegram/formatter.go`
- Create: `internal/telegram/debouncer.go`
- Create: `internal/telegram/bot.go`
- Test: `internal/telegram/bot_test.go`

**Interfaces:**
- Consumes: `config.Config`, `session.Manager`, `history.Lister`
- Produces:
  - `func SplitMessage(text string, limit int) []string`
  - `type Debouncer struct { ... }`
  - `type Bot struct { ... }`
  - `func NewBot(cfg *config.Config, lister history.Lister, clientFactory func(ctx context.Context, cwd string) (acp.Client, error)) (*Bot, error)`
  - `func (b *Bot) Run(ctx context.Context) error`

- [ ] **Step 1: Install `telegram-bot-api/v5` and write failing tests in `internal/telegram/bot_test.go`**

Run: `go get github.com/go-telegram-bot-api/telegram-bot-api/v5`

Create `internal/telegram/bot_test.go`:
```go
package telegram

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSplitMessage(t *testing.T) {
	short := "hello world"
	if got := SplitMessage(short, 4096); len(got) != 1 || got[0] != short {
		t.Fatalf("unexpected short split: %v", got)
	}

	long := strings.Repeat("a", 5000)
	chunks := SplitMessage(long, 4096)
	if len(chunks) != 2 || len(chunks[0]) != 4096 || len(chunks[1]) != 904 {
		t.Fatalf("unexpected chunk sizes: %d, %d", len(chunks[0]), len(chunks[1]))
	}
}

func TestAuthWhitelist(t *testing.T) {
	if !isAuthorized(12345, 12345) {
		t.Fatal("expected authorized user")
	}
	if isAuthorized(99999, 12345) {
		t.Fatal("expected unauthorized user to be rejected")
	}
}

func TestDebouncerBatchesUpdates(t *testing.T) {
	var mu sync.Mutex
	var flushed []string
	d := NewDebouncer(40*time.Millisecond, func(text string) {
		mu.Lock()
		flushed = append(flushed, text)
		mu.Unlock()
	})
	d.Push("a")
	d.Push("b")
	d.Push("c")
	time.Sleep(100 * time.Millisecond)
	d.FlushNow()

	mu.Lock()
	defer mu.Unlock()
	if len(flushed) != 1 || flushed[0] != "abc" {
		t.Fatalf("expected single batched flush 'abc', got %v", flushed)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/telegram/...`
Expected: FAIL.

- [ ] **Step 3: Implement `internal/telegram/formatter.go` and `internal/telegram/debouncer.go`**

Create `internal/telegram/formatter.go`:
```go
package telegram

const MaxTelegramMessageLen = 4096

func SplitMessage(text string, limit int) []string {
	if limit <= 0 {
		limit = MaxTelegramMessageLen
	}
	if len(text) <= limit {
		return []string{text}
	}
	var chunks []string
	for len(text) > limit {
		cut := limit
		// Prefer splitting at a newline near the boundary
		for i := limit - 1; i > limit-400 && i > 0; i-- {
			if text[i] == '\n' {
				cut = i + 1
				break
			}
		}
		chunks = append(chunks, text[:cut])
		text = text[cut:]
	}
	if len(text) > 0 {
		chunks = append(chunks, text)
	}
	return chunks
}
```

Create `internal/telegram/debouncer.go`:
```go
package telegram

import (
	"strings"
	"sync"
	"time"
)

type Debouncer struct {
	interval time.Duration
	onFlush  func(fullText string)

	mu      sync.Mutex
	buf     strings.Builder
	dirty   bool
	timer   *time.Timer
	stopped bool
}

func NewDebouncer(interval time.Duration, onFlush func(fullText string)) *Debouncer {
	return &Debouncer{interval: interval, onFlush: onFlush}
}

func (d *Debouncer) Push(chunk string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	d.buf.WriteString(chunk)
	d.dirty = true
	if d.timer == nil {
		d.timer = time.AfterFunc(d.interval, d.fire)
	}
}

func (d *Debouncer) fire() {
	d.mu.Lock()
	d.timer = nil
	if !d.dirty || d.stopped {
		d.mu.Unlock()
		return
	}
	d.dirty = false
	text := d.buf.String()
	d.mu.Unlock()
	d.onFlush(text)
}

func (d *Debouncer) FlushNow() {
	d.mu.Lock()
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	if !d.dirty {
		d.mu.Unlock()
		return
	}
	d.dirty = false
	text := d.buf.String()
	d.mu.Unlock()
	d.onFlush(text)
}
```

- [ ] **Step 4: Implement `internal/telegram/bot.go`**

```go
package telegram

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/msam/agy-remote-agent/internal/acp"
	"github.com/msam/agy-remote-agent/internal/config"
	"github.com/msam/agy-remote-agent/internal/history"
	"github.com/msam/agy-remote-agent/internal/session"
)

type streamView struct {
	debouncer *Debouncer
	msgIDs    []int
	lastSent  []string
}

type Bot struct {
	cfg     *config.Config
	api     *tgbotapi.BotAPI
	lister  history.Lister
	mgr     *session.Manager
	mu      sync.Mutex
	streams map[session.SessionKey]*streamView
}

func NewBot(cfg *config.Config, lister history.Lister, clientFactory func(ctx context.Context, cwd string) (acp.Client, error)) (*Bot, error) {
	api, err := tgbotapi.NewBotAPI(cfg.TelegramBotToken)
	if err != nil {
		return nil, fmt.Errorf("init telegram bot: %w", err)
	}
	b := &Bot{
		cfg:     cfg,
		api:     api,
		lister:  lister,
		streams: make(map[session.SessionKey]*streamView),
	}
	b.mgr = session.NewManager(cfg, clientFactory, b)
	return b, nil
}

func isAuthorized(userID, allowed int64) bool {
	return userID != 0 && userID == allowed
}

func (b *Bot) Run(ctx context.Context) error {
	u := tgbotapi.NewUpdate(0)
	u.Timeout = 30
	updates := b.api.GetUpdatesChan(u)

	for {
		select {
		case <-ctx.Done():
			b.api.StopReceivingUpdates()
			return nil
		case upd, ok := <-updates:
			if !ok {
				return nil
			}
			b.handleUpdate(ctx, upd)
		}
	}
}

func (b *Bot) handleUpdate(ctx context.Context, upd tgbotapi.Update) {
	if upd.CallbackQuery != nil {
		if upd.CallbackQuery.From == nil || !isAuthorized(upd.CallbackQuery.From.ID, b.cfg.AllowedUserID) {
			return
		}
		b.handleCallback(ctx, upd.CallbackQuery)
		return
	}
	if upd.Message == nil || upd.Message.From == nil {
		return
	}
	if !isAuthorized(upd.Message.From.ID, b.cfg.AllowedUserID) {
		return
	}
	b.handleMessage(ctx, upd.Message)
}

func (b *Bot) handleMessage(ctx context.Context, msg *tgbotapi.Message) {
	key := session.SessionKey{ChatID: msg.Chat.ID}
	if msg.IsCommand() {
		b.handleCommand(ctx, key, msg)
		return
	}

	var attachments []string
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		text = strings.TrimSpace(msg.Caption)
	}
	if len(msg.Photo) > 0 {
		largest := msg.Photo[len(msg.Photo)-1]
		if p, err := b.downloadFile(largest.FileID, "photo.jpg"); err == nil {
			attachments = append(attachments, p)
		}
	}
	if msg.Document != nil {
		if p, err := b.downloadFile(msg.Document.FileID, msg.Document.FileName); err == nil {
			attachments = append(attachments, p)
		}
	}
	if text == "" && len(attachments) == 0 {
		return
	}

	b.startStream(key)
	if err := b.mgr.SendPrompt(ctx, key, text, attachments); err != nil {
		b.sendText(key.ChatID, "⚠️ "+err.Error())
	}
}

func (b *Bot) handleCommand(ctx context.Context, key session.SessionKey, msg *tgbotapi.Message) {
	cmd := msg.Command()
	args := strings.TrimSpace(msg.CommandArguments())

	switch cmd {
	case "start", "help":
		b.sendText(key.ChatID, "Commands:\n/projects - Choose favorite workspace\n/cd <path> - Switch directory\n/new - Start new conversation\n/resume - Resume saved conversation\n/mode - Switch mode\n/model - Switch model\n/stop - Cancel running turn\n/status - Show current state")
	case "projects":
		var rows [][]tgbotapi.InlineKeyboardButton
		for _, ws := range b.cfg.Workspaces {
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData("📁 "+ws.Name, "ws:"+ws.Name),
			))
		}
		if len(rows) == 0 {
			b.sendText(key.ChatID, "No favorite workspaces configured. Use /cd <path>.")
			return
		}
		m := tgbotapi.NewMessage(key.ChatID, "Select a workspace:")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
		_, _ = b.api.Send(m)
	case "cd":
		if err := b.mgr.SwitchWorkspace(key, args); err != nil {
			b.sendText(key.ChatID, "❌ "+err.Error())
			return
		}
		b.sendText(key.ChatID, "📁 Workspace switched to: "+args)
	case "new":
		if err := b.mgr.NewConversation(key); err != nil {
			b.sendText(key.ChatID, "❌ "+err.Error())
			return
		}
		b.sendText(key.ChatID, "🆕 Started new conversation.")
	case "resume":
		convs, err := b.lister.List(ctx, 8)
		if err != nil {
			b.sendText(key.ChatID, "❌ "+err.Error())
			return
		}
		var rows [][]tgbotapi.InlineKeyboardButton
		for _, c := range convs {
			label := c.Title
			if len(label) > 36 {
				label = label[:36] + "…"
			}
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData(label, "resume:"+c.ID),
			))
		}
		if len(rows) == 0 {
			b.sendText(key.ChatID, "No saved conversations found.")
			return
		}
		m := tgbotapi.NewMessage(key.ChatID, "Select conversation to resume:")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
		_, _ = b.api.Send(m)
	case "mode":
		rows := [][]tgbotapi.InlineKeyboardButton{
			{
				tgbotapi.NewInlineKeyboardButtonData("plan", "mode:plan"),
				tgbotapi.NewInlineKeyboardButtonData("accept-edits", "mode:accept-edits"),
				tgbotapi.NewInlineKeyboardButtonData("auto", "mode:auto"),
			},
		}
		m := tgbotapi.NewMessage(key.ChatID, "Select execution mode:")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
		_, _ = b.api.Send(m)
	case "model":
		if len(b.cfg.Models) == 0 {
			b.sendText(key.ChatID, "No models configured in config.yaml.")
			return
		}
		var rows [][]tgbotapi.InlineKeyboardButton
		for _, mdl := range b.cfg.Models {
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData(mdl, "model:"+mdl),
			))
		}
		m := tgbotapi.NewMessage(key.ChatID, "Select model:")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
		_, _ = b.api.Send(m)
	case "stop":
		if err := b.mgr.CancelTurn(ctx, key); err != nil {
			b.sendText(key.ChatID, "⚠️ "+err.Error())
			return
		}
		b.sendText(key.ChatID, "🛑 Cancellation requested.")
	case "status":
		st := b.mgr.Status(key)
		b.sendText(key.ChatID, fmt.Sprintf("Workspace: %s\nSession: %s\nMode: %s\nModel: %s\nRunning: %v\nACP Connected: %v",
			st.Workspace, st.SessionID, st.Mode, st.Model, st.Running, st.Connected))
	}
}

func (b *Bot) handleCallback(ctx context.Context, cq *tgbotapi.CallbackQuery) {
	_, _ = b.api.Request(tgbotapi.NewCallback(cq.ID, ""))
	if cq.Message == nil {
		return
	}
	key := session.SessionKey{ChatID: cq.Message.Chat.ID}
	data := cq.Data

	switch {
	case strings.HasPrefix(data, "ws:"):
		name := strings.TrimPrefix(data, "ws:")
		ws, ok := b.cfg.FindWorkspace(name)
		if !ok {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ Workspace not found.")
			return
		}
		if err := b.mgr.SwitchWorkspace(key, ws.Path); err != nil {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ "+err.Error())
			return
		}
		b.editText(key.ChatID, cq.Message.MessageID, fmt.Sprintf("📁 Workspace: %s (%s)", ws.Name, ws.Path))
	case strings.HasPrefix(data, "resume:"):
		sid := strings.TrimPrefix(data, "resume:")
		if err := b.mgr.ResumeConversation(ctx, key, sid); err != nil {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ "+err.Error())
			return
		}
		b.editText(key.ChatID, cq.Message.MessageID, "▶️ Resumed session: "+sid)
	case strings.HasPrefix(data, "mode:"):
		mode := strings.TrimPrefix(data, "mode:")
		if err := b.mgr.SetMode(ctx, key, mode); err != nil {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ "+err.Error())
			return
		}
		b.editText(key.ChatID, cq.Message.MessageID, "⚙️ Mode set to: "+mode)
	case strings.HasPrefix(data, "model:"):
		mdl := strings.TrimPrefix(data, "model:")
		if err := b.mgr.SetModel(ctx, key, mdl); err != nil {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ "+err.Error())
			return
		}
		b.editText(key.ChatID, cq.Message.MessageID, "🧠 Model set to: "+mdl)
	case strings.HasPrefix(data, "perm:"):
		parts := strings.SplitN(strings.TrimPrefix(data, "perm:"), ":", 2)
		if len(parts) != 2 {
			return
		}
		reqID, optID := parts[0], parts[1]
		cancelled := optID == "__cancel__"
		if ok := b.mgr.ResolvePermission(reqID, optID, cancelled); !ok {
			b.editText(key.ChatID, cq.Message.MessageID, "⌛ Permission request expired.")
			return
		}
		if cancelled {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ Rejected by user")
		} else {
			b.editText(key.ChatID, cq.Message.MessageID, "✅ Approved ("+optID+")")
		}
	}
}

func (b *Bot) startStream(key session.SessionKey) {
	sent, err := b.api.Send(tgbotapi.NewMessage(key.ChatID, "⏳ Processing..."))
	if err != nil {
		return
	}
	sv := &streamView{
		msgIDs:   []int{sent.MessageID},
		lastSent: []string{""},
	}
	sv.debouncer = NewDebouncer(1200*time.Millisecond, func(fullText string) {
		b.flushStream(key, sv, fullText)
	})
	b.mu.Lock()
	b.streams[key] = sv
	b.mu.Unlock()
}

func (b *Bot) flushStream(key session.SessionKey, sv *streamView, fullText string) {
	if strings.TrimSpace(fullText) == "" {
		return
	}
	chunks := SplitMessage(fullText, MaxTelegramMessageLen)
	for i, chunk := range chunks {
		if i < len(sv.msgIDs) {
			if sv.lastSent[i] == chunk {
				continue
			}
			b.editText(key.ChatID, sv.msgIDs[i], chunk)
			sv.lastSent[i] = chunk
		} else {
			sent, err := b.api.Send(tgbotapi.NewMessage(key.ChatID, chunk))
			if err == nil {
				sv.msgIDs = append(sv.msgIDs, sent.MessageID)
				sv.lastSent = append(sv.lastSent, chunk)
			}
		}
	}
}

func (b *Bot) OnChunk(key session.SessionKey, text string) {
	b.mu.Lock()
	sv := b.streams[key]
	b.mu.Unlock()
	if sv != nil {
		sv.debouncer.Push(text)
	}
}

func (b *Bot) OnDone(key session.SessionKey, err error) {
	b.mu.Lock()
	sv := b.streams[key]
	delete(b.streams, key)
	b.mu.Unlock()
	if sv != nil {
		sv.debouncer.FlushNow()
	}
	if err != nil {
		b.sendText(key.ChatID, "❌ Turn ended with error: "+err.Error())
	}
}

func (b *Bot) OnPermission(key session.SessionKey, reqID string, req acp.PermissionRequest) {
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, opt := range req.Options {
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData(opt.Name, "perm:"+reqID+":"+opt.OptionID),
		))
	}
	if len(rows) == 0 {
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("Reject", "perm:"+reqID+":__cancel__"),
		))
	}
	body := fmt.Sprintf("🔐 Permission Required\n%s", req.Title)
	if req.Command != "" {
		body += "\n\n" + req.Command
	}
	m := tgbotapi.NewMessage(key.ChatID, body)
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, _ = b.api.Send(m)
}

func (b *Bot) downloadFile(fileID, name string) (string, error) {
	url, err := b.api.GetFileDirectURL(fileID)
	if err != nil {
		return "", err
	}
	resp, err := http.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if err := os.MkdirAll(b.cfg.TempDir, 0o755); err != nil {
		return "", err
	}
	if name == "" {
		name = "attachment"
	}
	dstPath := filepath.Join(b.cfg.TempDir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(name)))
	f, err := os.Create(dstPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(f, resp.Body); err != nil {
		return "", err
	}
	return dstPath, nil
}

func (b *Bot) sendText(chatID int64, text string) {
	for _, chunk := range SplitMessage(text, MaxTelegramMessageLen) {
		_, _ = b.api.Send(tgbotapi.NewMessage(chatID, chunk))
	}
}

func (b *Bot) editText(chatID int64, msgID int, text string) {
	edit := tgbotapi.NewEditMessageText(chatID, msgID, text)
	_, _ = b.api.Send(edit)
}
```

- [ ] **Step 5: Run tests and commit**

Run:
```powershell
go test -v ./internal/telegram/...
git add go.mod go.sum internal/telegram/
git commit -m "feat: add telegram bot adapter, debouncer, formatter, and auth tests"
```
Expected: PASS.

---

### Task 6: `cmd/agy-telegram` Entrypoint, `README.md` & Cross-Platform Build Verification

**Files:**
- Create: `cmd/agy-telegram/main.go`
- Create: `README.md`

- [ ] **Step 1: Create `cmd/agy-telegram/main.go`**

```go
package main

import (
	"context"
	"flag"
	"log"
	"os/signal"
	"syscall"

	"github.com/msam/agy-remote-agent/internal/acp"
	"github.com/msam/agy-remote-agent/internal/config"
	"github.com/msam/agy-remote-agent/internal/history"
	"github.com/msam/agy-remote-agent/internal/telegram"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "Path to YAML configuration file")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lister := &history.CLILister{AgyPath: cfg.AgyPath}
	bot, err := telegram.NewBot(cfg, lister, func(c context.Context, cwd string) (acp.Client, error) {
		return acp.StartProcess(c, cfg.AgyPath, cwd)
	})
	if err != nil {
		log.Fatalf("create bot: %v", err)
	}

	log.Printf("agy-telegram started (allowed_user_id=%d, agy=%s)", cfg.AllowedUserID, cfg.AgyPath)
	if err := bot.Run(ctx); err != nil {
		log.Fatalf("bot exited: %v", err)
	}
	log.Println("agy-telegram stopped cleanly")
}
```

- [ ] **Step 2: Create `README.md`**

```markdown
# agy-telegram

Remote Telegram bridge for `agy-cli` (`agy acp --stdio`) enabling interactive vibe coding from Telegram on Windows and Linux.

## Setup

1. Copy `config.example.yaml` to `config.yaml` and fill in `telegram_bot_token`, `allowed_user_id`, and `workspaces`.
2. Build and run:
   ```bash
   go build -o agy-telegram ./cmd/agy-telegram
   ./agy-telegram -config config.yaml
   ```
3. Cross-compile for Linux from Windows PowerShell:
   ```powershell
   $env:GOOS="linux"; $env:GOARCH="amd64"; go build -o agy-telegram-linux ./cmd/agy-telegram
   ```
```

- [ ] **Step 3: Run full test suite and cross-platform builds**

Run:
```powershell
go test -v ./...
go build ./cmd/agy-telegram
$env:GOOS="linux"; $env:GOARCH="amd64"; go build -o agy-telegram-linux ./cmd/agy-telegram; Remove-Item env:GOOS, env:GOARCH
Remove-Item agy-telegram.exe, agy-telegram-linux -ErrorAction SilentlyContinue
```
Expected: All unit tests PASS, and both Windows and Linux binaries compile without error.

- [ ] **Step 4: Commit**

Run:
```powershell
git add cmd/agy-telegram/main.go README.md
git commit -m "feat: add agy-telegram entrypoint and cross-platform build docs"
```
Expected: Clean commit.

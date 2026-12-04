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

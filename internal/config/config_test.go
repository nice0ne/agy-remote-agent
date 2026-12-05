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

func TestParseByteSize(t *testing.T) {
	tests := []struct {
		input   string
		want    int64
		wantErr bool
	}{
		{input: "1024", want: 1024},
		{input: "1024B", want: 1024},
		{input: "512KB", want: 512 * 1024},
		{input: "500MB", want: 500 * 1024 * 1024},
		{input: "2GB", want: 2 * 1024 * 1024 * 1024},
		{input: " 5mb ", want: 5 * 1024 * 1024},
		{input: "1gb", want: 1024 * 1024 * 1024},
		{input: "", wantErr: true},
		{input: "   ", wantErr: true},
		{input: "0", wantErr: true},
		{input: "0MB", wantErr: true},
		{input: "-5MB", wantErr: true},
		{input: "abc", wantErr: true},
		{input: "10TB", wantErr: true},
		{input: "MB", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			got, err := ParseByteSize(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseByteSize(%q) expected error, got %d", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseByteSize(%q) unexpected error: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("ParseByteSize(%q) = %d, want %d", tc.input, got, tc.want)
			}
		})
	}
}

func TestLoadUploadDefaultsAndOverrides(t *testing.T) {
	dir := t.TempDir()

	// Test defaults when upload section is omitted
	cfgPathDefaults := filepath.Join(dir, "defaults.yaml")
	yamlDefaults := `
telegram_bot_token: "tok"
allowed_user_id: 123
temp_dir: "` + filepath.ToSlash(dir) + `"
`
	if err := os.WriteFile(cfgPathDefaults, []byte(yamlDefaults), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPathDefaults)
	if err != nil {
		t.Fatalf("Load defaults failed: %v", err)
	}
	if cfg.Upload.Enabled {
		t.Fatalf("expected Upload.Enabled false by default")
	}
	if cfg.Upload.ListenAddr != "127.0.0.1:8080" {
		t.Fatalf("expected default ListenAddr 127.0.0.1:8080, got %q", cfg.Upload.ListenAddr)
	}
	if cfg.Upload.Dir != filepath.Join(dir, "uploads") {
		t.Fatalf("expected default Dir %q, got %q", filepath.Join(dir, "uploads"), cfg.Upload.Dir)
	}
	if cfg.Upload.MaxFileSize != 500*1024*1024 {
		t.Fatalf("expected default MaxFileSize 500MB, got %d", cfg.Upload.MaxFileSize)
	}
	if cfg.Upload.ChunkSize != 5*1024*1024 {
		t.Fatalf("expected default ChunkSize 5MB, got %d", cfg.Upload.ChunkSize)
	}
	if cfg.Upload.TokenTTL != 30*time.Minute {
		t.Fatalf("expected default TokenTTL 30m, got %v", cfg.Upload.TokenTTL)
	}
	if cfg.Upload.PartialTTL != 24*time.Hour {
		t.Fatalf("expected default PartialTTL 24h, got %v", cfg.Upload.PartialTTL)
	}

	// Test YAML values + env overrides
	uploadDir := filepath.Join(dir, "custom-uploads")
	cfgPathCustom := filepath.Join(dir, "custom.yaml")
	yamlCustom := `
telegram_bot_token: "tok"
allowed_user_id: 123
upload:
  enabled: true
  listen_addr: "0.0.0.0:9000"
  public_url: "https://old.example.com/"
  dir: "` + filepath.ToSlash(uploadDir) + `"
  auth_token: "yaml-secret"
  max_file_size: "2GB"
  chunk_size: "10MB"
  token_ttl: "15m"
  partial_ttl: "48h"
`
	if err := os.WriteFile(cfgPathCustom, []byte(yamlCustom), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("UPLOAD_AUTH_TOKEN", "env-secret")
	t.Setenv("UPLOAD_PUBLIC_URL", "https://upload.example.com///")
	t.Setenv("UPLOAD_LISTEN_ADDR", "127.0.0.1:9090")

	cfg2, err := Load(cfgPathCustom)
	if err != nil {
		t.Fatalf("Load custom failed: %v", err)
	}
	if !cfg2.Upload.Enabled {
		t.Fatalf("expected Upload.Enabled true")
	}
	if cfg2.Upload.ListenAddr != "127.0.0.1:9090" {
		t.Fatalf("expected env ListenAddr 127.0.0.1:9090, got %q", cfg2.Upload.ListenAddr)
	}
	if cfg2.Upload.PublicURL != "https://upload.example.com" {
		t.Fatalf("expected trimmed PublicURL https://upload.example.com, got %q", cfg2.Upload.PublicURL)
	}
	if cfg2.Upload.Dir != filepath.Clean(uploadDir) {
		t.Fatalf("expected Dir %q, got %q", filepath.Clean(uploadDir), cfg2.Upload.Dir)
	}
	if cfg2.Upload.AuthToken != "env-secret" {
		t.Fatalf("expected env AuthToken env-secret, got %q", cfg2.Upload.AuthToken)
	}
	if cfg2.Upload.MaxFileSize != 2*1024*1024*1024 {
		t.Fatalf("expected MaxFileSize 2GB, got %d", cfg2.Upload.MaxFileSize)
	}
	if cfg2.Upload.ChunkSize != 10*1024*1024 {
		t.Fatalf("expected ChunkSize 10MB, got %d", cfg2.Upload.ChunkSize)
	}
	if cfg2.Upload.TokenTTL != 15*time.Minute {
		t.Fatalf("expected TokenTTL 15m, got %v", cfg2.Upload.TokenTTL)
	}
	if cfg2.Upload.PartialTTL != 48*time.Hour {
		t.Fatalf("expected PartialTTL 48h, got %v", cfg2.Upload.PartialTTL)
	}
}

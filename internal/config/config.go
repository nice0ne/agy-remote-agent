package config

import (
	"errors"
	"fmt"
	"math"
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

type rawUploadConfig struct {
	Enabled         bool   `yaml:"enabled"`
	ListenAddr      string `yaml:"listen_addr"`
	PublicURL       string `yaml:"public_url"`
	Cloudflared     bool   `yaml:"cloudflared"`
	CloudflaredPath string `yaml:"cloudflared_path"`
	Dir             string `yaml:"dir"`
	AuthToken       string `yaml:"auth_token"`
	MaxFileSize     string `yaml:"max_file_size"`
	ChunkSize       string `yaml:"chunk_size"`
	TokenTTL        string `yaml:"token_ttl"`
	PartialTTL      string `yaml:"partial_ttl"`
}

type UploadConfig struct {
	Enabled         bool
	ListenAddr      string
	PublicURL       string
	Cloudflared     bool
	CloudflaredPath string
	Dir             string
	AuthToken       string
	MaxFileSize     int64
	ChunkSize       int64
	TokenTTL        time.Duration
	PartialTTL      time.Duration
}

type rawConfig struct {
	TelegramBotToken  string          `yaml:"telegram_bot_token"`
	AllowedUserID     int64           `yaml:"allowed_user_id"`
	AgyPath           string          `yaml:"agy_path"`
	DefaultMode       string          `yaml:"default_mode"`
	DefaultModel      string          `yaml:"default_model"`
	PermissionTimeout string          `yaml:"permission_timeout"`
	TempDir           string          `yaml:"temp_dir"`
	Models            []string        `yaml:"models"`
	Workspaces        []Workspace     `yaml:"workspaces"`
	Upload            rawUploadConfig `yaml:"upload"`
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
	Upload            UploadConfig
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
	if v := strings.TrimSpace(os.Getenv("UPLOAD_AUTH_TOKEN")); v != "" {
		raw.Upload.AuthToken = v
	}
	if v := strings.TrimSpace(os.Getenv("UPLOAD_PUBLIC_URL")); v != "" {
		raw.Upload.PublicURL = v
	}
	if v := strings.TrimSpace(os.Getenv("UPLOAD_LISTEN_ADDR")); v != "" {
		raw.Upload.ListenAddr = v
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

	uploadCfg, err := parseUploadConfig(raw.Upload, tempDir)
	if err != nil {
		return nil, err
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
		Upload:            uploadCfg,
	}, nil
}

func parseUploadConfig(raw rawUploadConfig, tempDir string) (UploadConfig, error) {
	listenAddr := strings.TrimSpace(raw.ListenAddr)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:8080"
	}

	publicURL := strings.TrimRight(strings.TrimSpace(raw.PublicURL), "/")

	uploadDir := strings.TrimSpace(raw.Dir)
	if uploadDir == "" {
		uploadDir = filepath.Join(tempDir, "uploads")
	} else {
		uploadDir = filepath.Clean(filepath.FromSlash(uploadDir))
	}

	maxFileSize := int64(500 * 1024 * 1024)
	if strings.TrimSpace(raw.MaxFileSize) != "" {
		sz, err := ParseByteSize(raw.MaxFileSize)
		if err != nil {
			return UploadConfig{}, fmt.Errorf("invalid upload.max_file_size: %w", err)
		}
		maxFileSize = sz
	}

	chunkSize := int64(5 * 1024 * 1024)
	if strings.TrimSpace(raw.ChunkSize) != "" {
		sz, err := ParseByteSize(raw.ChunkSize)
		if err != nil {
			return UploadConfig{}, fmt.Errorf("invalid upload.chunk_size: %w", err)
		}
		chunkSize = sz
	}

	tokenTTL := 30 * time.Minute
	if strings.TrimSpace(raw.TokenTTL) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(raw.TokenTTL))
		if err != nil || d <= 0 {
			return UploadConfig{}, fmt.Errorf("invalid upload.token_ttl: %q", raw.TokenTTL)
		}
		tokenTTL = d
	}

	partialTTL := 24 * time.Hour
	if strings.TrimSpace(raw.PartialTTL) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(raw.PartialTTL))
		if err != nil || d <= 0 {
			return UploadConfig{}, fmt.Errorf("invalid upload.partial_ttl: %q", raw.PartialTTL)
		}
		partialTTL = d
	}

	cloudflaredPath := strings.TrimSpace(raw.CloudflaredPath)
	if cloudflaredPath == "" {
		cloudflaredPath = "cloudflared"
	}

	return UploadConfig{
		Enabled:         raw.Enabled,
		ListenAddr:      listenAddr,
		PublicURL:       publicURL,
		Cloudflared:     raw.Cloudflared,
		CloudflaredPath: cloudflaredPath,
		Dir:             uploadDir,
		AuthToken:       strings.TrimSpace(raw.AuthToken),
		MaxFileSize:     maxFileSize,
		ChunkSize:       chunkSize,
		TokenTTL:        tokenTTL,
		PartialTTL:      partialTTL,
	}, nil
}

// ParseByteSize parses a human-readable byte size (e.g. "500MB", "2GB", "512KB", "1024")
// using base-1024 units (B, KB, MB, GB). Rejects empty, non-positive, or invalid values.
func ParseByteSize(s string) (int64, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, errors.New("byte size cannot be empty")
	}

	upper := strings.ToUpper(trimmed)
	units := []struct {
		suffix string
		mult   int64
	}{
		{"GB", 1024 * 1024 * 1024},
		{"MB", 1024 * 1024},
		{"KB", 1024},
		{"B", 1},
	}

	mult := int64(1)
	numPart := trimmed
	for _, u := range units {
		if strings.HasSuffix(upper, u.suffix) {
			mult = u.mult
			numPart = strings.TrimSpace(trimmed[:len(trimmed)-len(u.suffix)])
			break
		}
	}

	if numPart == "" {
		return 0, fmt.Errorf("invalid byte size %q", s)
	}

	val, err := strconv.ParseInt(numPart, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid byte size %q: %w", s, err)
	}
	if val <= 0 {
		return 0, fmt.Errorf("byte size must be positive: %q", s)
	}
	if val > math.MaxInt64/mult {
		return 0, fmt.Errorf("byte size %q overflows int64", s)
	}
	return val * mult, nil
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

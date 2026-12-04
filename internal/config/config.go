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

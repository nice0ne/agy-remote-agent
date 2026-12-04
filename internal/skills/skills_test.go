package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListFromDir(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "ubuntu-deploy")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := `---
name: ubuntu-deploy
description: Deploy Go binaries as systemd services on Ubuntu
---
# Ubuntu Deploy
Steps here.
`
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// Directory without SKILL.md should be ignored
	if err := os.MkdirAll(filepath.Join(root, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := ListFromDir(root, "global")
	if err != nil {
		t.Fatalf("ListFromDir failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(got))
	}
	if got[0].Name != "ubuntu-deploy" || got[0].Scope != "global" {
		t.Fatalf("unexpected skill metadata: %+v", got[0])
	}
	if got[0].Description != "Deploy Go binaries as systemd services on Ubuntu" {
		t.Fatalf("unexpected description: %q", got[0].Description)
	}
}

func TestListFromMissingDirReturnsEmpty(t *testing.T) {
	got, err := ListFromDir(filepath.Join(t.TempDir(), "does-not-exist"), "global")
	if err != nil {
		t.Fatalf("expected nil error for missing dir, got %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 skills, got %d", len(got))
	}
}

package telegram

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/msam/agy-remote-agent/internal/config"
	"github.com/msam/agy-remote-agent/internal/upload"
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

func TestBuildLearnPrompt(t *testing.T) {
	p1 := buildLearnPrompt("")
	if !strings.Contains(p1, "SKILL.md") {
		t.Fatalf("expected SKILL.md instruction, got %q", p1)
	}
	p2 := buildLearnPrompt("ubuntu systemd")
	if !strings.Contains(p2, "ubuntu systemd") {
		t.Fatalf("expected topic in prompt, got %q", p2)
	}
}

func TestFormatUploadLinkMessage(t *testing.T) {
	b := &Bot{
		cfg: &config.Config{
			Upload: config.UploadConfig{
				ListenAddr: "127.0.0.1:8080",
				PublicURL:  "https://upload.example.com/",
				TokenTTL:   15 * time.Minute,
			},
		},
	}

	msgWithPub := b.FormatUploadLinkMessage("tok123")
	if !strings.Contains(msgWithPub, "https://upload.example.com/?t=tok123") {
		t.Fatalf("expected public upload URL in message, got %q", msgWithPub)
	}
	if !strings.Contains(msgWithPub, "15m0s") {
		t.Fatalf("expected TTL in message, got %q", msgWithPub)
	}

	b.cfg.Upload.PublicURL = ""
	msgNoPub := b.FormatUploadLinkMessage("tok456")
	if !strings.Contains(msgNoPub, "http://127.0.0.1:8080/?t=tok456") {
		t.Fatalf("expected listen addr URL in message, got %q", msgNoPub)
	}
	if !strings.Contains(msgNoPub, "public_url") {
		t.Fatalf("expected public_url note in message, got %q", msgNoPub)
	}
}

func TestFormatUploadCompleteMessage(t *testing.T) {
	msgMB := FormatUploadCompleteMessage(upload.CompletedFile{
		ID:       "up-1",
		Filename: "dataset.tar.gz",
		Path:     "/srv/uploads/dataset.tar.gz",
		Size:     214119219,
	})
	if !strings.Contains(msgMB, "dataset.tar.gz") {
		t.Fatalf("expected filename in message, got %q", msgMB)
	}
	if !strings.Contains(msgMB, "204.2 MB") {
		t.Fatalf("expected 204.2 MB in message, got %q", msgMB)
	}
	if !strings.Contains(msgMB, "`/srv/uploads/dataset.tar.gz`") {
		t.Fatalf("expected backtick-wrapped path in message, got %q", msgMB)
	}

	msgKB := FormatUploadCompleteMessage(upload.CompletedFile{
		Filename: "notes.txt",
		Path:     "/srv/uploads/notes.txt",
		Size:     2048,
	})
	if !strings.Contains(msgKB, "2.0 KB") {
		t.Fatalf("expected 2.0 KB in message, got %q", msgKB)
	}

	msgB := FormatUploadCompleteMessage(upload.CompletedFile{
		Filename: "tiny.bin",
		Path:     "/srv/uploads/tiny.bin",
		Size:     512,
	})
	if !strings.Contains(msgB, "512 B") {
		t.Fatalf("expected 512 B in message, got %q", msgB)
	}
}


func TestFormatUploadLinkMessageDynamicURL(t *testing.T) {
	b := &Bot{
		cfg: &config.Config{
			Upload: config.UploadConfig{
				Enabled:    true,
				ListenAddr: "127.0.0.1:8080",
				TokenTTL:   30 * time.Minute,
			},
		},
	}
	b.SetUploadPublicURL("https://auto-tunnel.trycloudflare.com/")
	got := b.FormatUploadLinkMessage("tok123")
	if !strings.Contains(got, "https://auto-tunnel.trycloudflare.com/?t=tok123") {
		t.Fatalf("unexpected dynamic link message: %q", got)
	}
}

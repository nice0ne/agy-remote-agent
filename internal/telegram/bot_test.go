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

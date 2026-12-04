package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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

	mu         sync.Mutex
	resolved   string
	cancelled  bool
	cancelID   string
	mode       string
	model      string
	loadedID   string
	closed     bool
	promptErr  error
	promptWait time.Duration
}

func newFakeACP() *fakeACP {
	return &fakeACP{
		updates:    make(chan acp.SessionUpdate, 8),
		perms:      make(chan acp.PermissionRequest, 8),
		done:       make(chan error, 1),
		promptWait: 50 * time.Millisecond,
	}
}

func (f *fakeACP) Initialize(context.Context) error                   { return nil }
func (f *fakeACP) NewSession(context.Context, string) (string, error) { return "s1", nil }
func (f *fakeACP) LoadSession(_ context.Context, sessionID, _ string) error {
	f.mu.Lock()
	f.loadedID = sessionID
	f.mu.Unlock()
	return nil
}
func (f *fakeACP) Cancel(_ context.Context, sessionID string) error {
	f.mu.Lock()
	f.cancelID = sessionID
	f.mu.Unlock()
	return nil
}
func (f *fakeACP) SetMode(_ context.Context, _ string, mode string) error {
	f.mu.Lock()
	f.mode = mode
	f.mu.Unlock()
	return nil
}
func (f *fakeACP) SetModel(_ context.Context, _ string, model string) error {
	f.mu.Lock()
	f.model = model
	f.mu.Unlock()
	return nil
}
func (f *fakeACP) Updates() <-chan acp.SessionUpdate                { return f.updates }
func (f *fakeACP) PermissionRequests() <-chan acp.PermissionRequest { return f.perms }
func (f *fakeACP) Done() <-chan error                               { return f.done }
func (f *fakeACP) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}
func (f *fakeACP) RespondPermission(_ json.RawMessage, opt string, cancelled bool) error {
	f.mu.Lock()
	f.resolved = opt
	f.cancelled = cancelled
	f.mu.Unlock()
	return nil
}
func (f *fakeACP) Prompt(_ context.Context, _ string, _ string, _ []string) error {
	f.updates <- acp.SessionUpdate{SessionID: "s1", Kind: "agent_message_chunk", Text: "ok"}
	f.perms <- acp.PermissionRequest{RPCID: json.RawMessage("1"), SessionID: "s1", Title: "Edit"}
	time.Sleep(f.promptWait)
	return f.promptErr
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

	st := mgr.Status(key)
	if st.Running || !st.Connected || st.SessionID != "s1" || st.Workspace != dir {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestManagerAttachmentCleanup(t *testing.T) {
	wsDir := t.TempDir()
	tempDir := t.TempDir()
	outsideDir := t.TempDir()

	tempFile := filepath.Join(tempDir, "upload.png")
	if err := os.WriteFile(tempFile, []byte("img"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		DefaultMode:       "accept-edits",
		PermissionTimeout: 200 * time.Millisecond,
		TempDir:           tempDir,
		Workspaces:        []config.Workspace{{Name: "w", Path: wsDir}},
	}
	fake := newFakeACP()
	fake.promptWait = 10 * time.Millisecond
	sink := &fakeSink{doneCh: make(chan error, 1)}
	mgr := NewManager(cfg, func(context.Context, string) (acp.Client, error) {
		return fake, nil
	}, sink)

	key := SessionKey{ChatID: 2}
	if err := mgr.SendPrompt(context.Background(), key, "hi", []string{tempFile, outsideFile}); err != nil {
		t.Fatal(err)
	}

	if err := <-sink.doneCh; err != nil {
		t.Fatalf("unexpected turn error: %v", err)
	}

	if _, err := os.Stat(tempFile); !os.IsNotExist(err) {
		t.Fatalf("expected temp attachment %q to be removed, err=%v", tempFile, err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("expected outside attachment %q to remain, err=%v", outsideFile, err)
	}
}

func TestManagerSessionLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		DefaultMode:       "ask",
		DefaultModel:      "gemini-2.5-pro",
		PermissionTimeout: 200 * time.Millisecond,
		Workspaces:        []config.Workspace{{Name: "w", Path: dir}},
	}
	fake := newFakeACP()
	fake.promptWait = 10 * time.Millisecond
	sink := &fakeSink{doneCh: make(chan error, 1)}
	mgr := NewManager(cfg, func(context.Context, string) (acp.Client, error) {
		return fake, nil
	}, sink)

	key := SessionKey{ChatID: 3, ThreadID: 9}
	if err := mgr.ResumeConversation(context.Background(), key, "s-prev"); err != nil {
		t.Fatal(err)
	}
	if st := mgr.Status(key); st.SessionID != "s-prev" {
		t.Fatalf("expected resumed session ID s-prev, got %q", st.SessionID)
	}
	if err := mgr.SetMode(context.Background(), key, "bypass"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetModel(context.Background(), key, "claude-4"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.CancelTurn(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	if err := mgr.NewConversation(key); err != nil {
		t.Fatal(err)
	}
	if st := mgr.Status(key); st.SessionID != "" {
		t.Fatalf("expected empty session ID after NewConversation, got %q", st.SessionID)
	}
}

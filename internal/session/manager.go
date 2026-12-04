package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	updatesCh := client.Updates()
	permsCh := client.PermissionRequests()
	doneCh := client.Done()

	for {
		select {
		case upd, ok := <-updatesCh:
			if !ok {
				updatesCh = nil
				continue
			}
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
		case req, ok := <-permsCh:
			if !ok {
				permsCh = nil
				continue
			}
			reqID := fmt.Sprintf("p-%d", m.seq.Add(1))
			ch := make(chan permDecision, 1)
			m.mu.Lock()
			m.perms[reqID] = &pendingPerm{ch: ch, client: client, req: req}
			m.mu.Unlock()

			m.sink.OnPermission(key, reqID, req)
			go m.waitPermission(reqID, ch, client, req)
		case <-doneCh:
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

	atts := append([]string(nil), attachments...)
	go func() {
		var turnErr error
		defer func() {
			m.mu.Lock()
			st.running = false
			m.mu.Unlock()
			m.cleanupTempAttachments(atts)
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
		turnErr = client.Prompt(ctx, sid, text, atts)
	}()

	return nil
}

func (m *Manager) cleanupTempAttachments(attachments []string) {
	if m.cfg == nil || m.cfg.TempDir == "" || len(attachments) == 0 {
		return
	}
	absTempDir, err := filepath.Abs(m.cfg.TempDir)
	if err != nil {
		return
	}
	for _, att := range attachments {
		if att == "" {
			continue
		}
		absAtt, err := filepath.Abs(att)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absTempDir, absAtt)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		_ = os.Remove(absAtt)
	}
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

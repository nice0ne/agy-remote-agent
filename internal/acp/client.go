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
			Title    string `json:"title"`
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

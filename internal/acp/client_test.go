package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestPipeClientInitializePromptAndPermission(t *testing.T) {
	srvR, cliW := io.Pipe()
	cliR, srvW := io.Pipe()

	client := NewPipeClient(cliR, cliW)
	defer client.Close()

	// Simulated ACP server goroutine
	go func() {
		scanner := bufio.NewScanner(srvR)
		for scanner.Scan() {
			var req rpcMessage
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				resp := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"protocolVersion":1}}` + "\n"
				_, _ = srvW.Write([]byte(resp))
			case "session/new":
				resp := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"sessionId":"sess-1"}}` + "\n"
				_, _ = srvW.Write([]byte(resp))
			case "session/prompt":
				// Send streaming update
				upd := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello "}}}}` + "\n"
				_, _ = srvW.Write([]byte(upd))
				// Send permission request
				perm := `{"jsonrpc":"2.0","id":99,"method":"session/request_permission","params":{"sessionId":"sess-1","toolCall":{"title":"Run go test"},"options":[{"optionId":"allow_once","name":"Allow","kind":"allow_once"},{"optionId":"reject_once","name":"Reject","kind":"reject_once"}]}}` + "\n"
				_, _ = srvW.Write([]byte(perm))

				// Wait for permission response
				if scanner.Scan() {
					var permResp rpcMessage
					_ = json.Unmarshal(scanner.Bytes(), &permResp)
					if !strings.Contains(string(permResp.Result), "allow_once") {
						t.Errorf("expected allow_once, got %s", string(permResp.Result))
					}
				}
				// Finish prompt
				resp := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"stopReason":"end_turn"}}` + "\n"
				_, _ = srvW.Write([]byte(resp))
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	sessID, err := client.NewSession(ctx, t.TempDir())
	if err != nil || sessID != "sess-1" {
		t.Fatalf("NewSession failed: sessID=%q err=%v", sessID, err)
	}

	promptErrCh := make(chan error, 1)
	go func() {
		promptErrCh <- client.Prompt(ctx, sessID, "hi", nil)
	}()

	select {
	case upd := <-client.Updates():
		if upd.Text != "Hello " {
			t.Fatalf("expected 'Hello ', got %q", upd.Text)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for update")
	}

	select {
	case pr := <-client.PermissionRequests():
		if pr.Title != "Run go test" || len(pr.Options) != 2 {
			t.Fatalf("unexpected permission request: %+v", pr)
		}
		if err := client.RespondPermission(pr.RPCID, "allow_once", false); err != nil {
			t.Fatalf("RespondPermission failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for permission request")
	}

	if err := <-promptErrCh; err != nil {
		t.Fatalf("Prompt failed: %v", err)
	}
}

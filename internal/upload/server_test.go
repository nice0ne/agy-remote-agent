package upload

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/msam/agy-remote-agent/internal/config"
)

func newTestServer(t *testing.T, maxFileSize, chunkSize int64, onComplete func(context.Context, CompletedFile)) (*Server, *TokenStore, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.UploadConfig{
		Enabled:     true,
		ListenAddr:  "127.0.0.1:0",
		Dir:         dir,
		AuthToken:   "test-secret-token",
		MaxFileSize: maxFileSize,
		ChunkSize:   chunkSize,
		TokenTTL:    10 * time.Minute,
		PartialTTL:  24 * time.Hour,
	}
	tokens := NewTokenStore(cfg.AuthToken, cfg.TokenTTL)
	srv, err := NewServer(cfg, tokens, onComplete)
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	return srv, tokens, dir
}

func doAuthRequest(t *testing.T, method, url string, body io.Reader, token string, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, url, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do(%s %s): %v", method, url, err)
	}
	return resp
}

func TestServerMultiChunkUploadAndComplete(t *testing.T) {
	var completed []CompletedFile
	srv, _, dir := newTestServer(t, 1024*1024, 6, func(_ context.Context, cf CompletedFile) {
		completed = append(completed, cf)
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unauthenticated request should fail closed with 401.
	unauthResp := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", strings.NewReader(`{"filename":"a.txt","size":5}`), "", nil)
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthResp.StatusCode)
	}

	payload := []byte("hello world!") // 12 bytes, uploaded in 2 chunks of 6
	createBody := `{"filename":"notes.txt","size":12}`
	resp := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", strings.NewReader(createBody), "test-secret-token", map[string]string{
		"Content-Type": "application/json",
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/uploads status = %d, want 201", resp.StatusCode)
	}

	var created struct {
		ID        string `json:"id"`
		Offset    int64  `json:"offset"`
		ChunkSize int64  `json:"chunk_size"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.ID == "" || created.Offset != 0 || created.ChunkSize != 6 {
		t.Fatalf("unexpected create response: %+v", created)
	}

	// Chunk 1: bytes 0..6
	patch1 := doAuthRequest(t, http.MethodPatch, ts.URL+"/api/uploads/"+created.ID, bytes.NewReader(payload[:6]), "test-secret-token", map[string]string{
		"Upload-Offset": "0",
	})
	defer patch1.Body.Close()
	if patch1.StatusCode != http.StatusOK {
		t.Fatalf("PATCH chunk 1 status = %d, want 200", patch1.StatusCode)
	}
	var p1 struct {
		ID       string `json:"id"`
		Offset   int64  `json:"offset"`
		Complete bool   `json:"complete"`
	}
	if err := json.NewDecoder(patch1.Body).Decode(&p1); err != nil {
		t.Fatalf("decode patch1: %v", err)
	}
	if p1.Offset != 6 || p1.Complete {
		t.Fatalf("unexpected patch1 response: %+v", p1)
	}

	// Chunk 2: bytes 6..12
	patch2 := doAuthRequest(t, http.MethodPatch, ts.URL+"/api/uploads/"+created.ID, bytes.NewReader(payload[6:]), "test-secret-token", map[string]string{
		"Upload-Offset": "6",
	})
	defer patch2.Body.Close()
	if patch2.StatusCode != http.StatusOK {
		t.Fatalf("PATCH chunk 2 status = %d, want 200", patch2.StatusCode)
	}
	var p2 struct {
		ID       string `json:"id"`
		Offset   int64  `json:"offset"`
		Complete bool   `json:"complete"`
		Path     string `json:"path"`
	}
	if err := json.NewDecoder(patch2.Body).Decode(&p2); err != nil {
		t.Fatalf("decode patch2: %v", err)
	}
	if p2.Offset != 12 || !p2.Complete || p2.Path == "" {
		t.Fatalf("unexpected patch2 response: %+v", p2)
	}
	if !strings.HasPrefix(p2.Path, dir) || !strings.HasSuffix(p2.Path, "-notes.txt") {
		t.Fatalf("unexpected final path %q (dir=%q)", p2.Path, dir)
	}

	// Verify exact file bytes on disk.
	gotBytes, err := os.ReadFile(p2.Path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", p2.Path, err)
	}
	if !bytes.Equal(gotBytes, payload) {
		t.Fatalf("file bytes = %q, want %q", gotBytes, payload)
	}

	// Verify partial files were cleaned up.
	if _, err := os.Stat(filepath.Join(dir, ".partial", created.ID+".part")); !os.IsNotExist(err) {
		t.Fatalf("expected .part file to be removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".partial", created.ID+".meta.json")); !os.IsNotExist(err) {
		t.Fatalf("expected .meta.json file to be removed, stat err = %v", err)
	}

	// Verify onComplete callback was invoked.
	if len(completed) != 1 {
		t.Fatalf("len(completed) = %d, want 1", len(completed))
	}
	if completed[0].ID != created.ID || completed[0].Filename != "notes.txt" || completed[0].Path != p2.Path || completed[0].Size != 12 {
		t.Fatalf("unexpected CompletedFile: %+v", completed[0])
	}
}

func TestServerConflictAndResume(t *testing.T) {
	srv, _, _ := newTestServer(t, 1024*1024, 100, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", strings.NewReader(`{"filename":"resume.bin","size":10}`), "test-secret-token", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, want 201", resp.StatusCode)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)

	// Upload first 4 bytes.
	p1 := doAuthRequest(t, http.MethodPatch, ts.URL+"/api/uploads/"+created.ID, strings.NewReader("abcd"), "test-secret-token", map[string]string{
		"Upload-Offset": "0",
	})
	p1.Body.Close()
	if p1.StatusCode != http.StatusOK {
		t.Fatalf("patch1 status = %d, want 200", p1.StatusCode)
	}

	// Send wrong offset (0 instead of 4) -> 409 Conflict with actual offset 4.
	conflictResp := doAuthRequest(t, http.MethodPatch, ts.URL+"/api/uploads/"+created.ID, strings.NewReader("efghij"), "test-secret-token", map[string]string{
		"Upload-Offset": "0",
	})
	defer conflictResp.Body.Close()
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("conflict status = %d, want 409", conflictResp.StatusCode)
	}
	var conflictBody struct {
		Error  string `json:"error"`
		Offset int64  `json:"offset"`
	}
	if err := json.NewDecoder(conflictResp.Body).Decode(&conflictBody); err != nil {
		t.Fatalf("decode conflict: %v", err)
	}
	if conflictBody.Offset != 4 {
		t.Fatalf("conflict offset = %d, want 4", conflictBody.Offset)
	}

	// GET /api/uploads/{id} to check offset.
	getResp := doAuthRequest(t, http.MethodGet, ts.URL+"/api/uploads/"+created.ID, nil, "test-secret-token", nil)
	defer getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getResp.StatusCode)
	}
	var statusBody struct {
		ID       string `json:"id"`
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
		Offset   int64  `json:"offset"`
		Complete bool   `json:"complete"`
	}
	if err := json.NewDecoder(getResp.Body).Decode(&statusBody); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if statusBody.Offset != 4 || statusBody.Size != 10 || statusBody.Filename != "resume.bin" || statusBody.Complete {
		t.Fatalf("unexpected GET status: %+v", statusBody)
	}

	// Resume from offset 4 and complete.
	p2 := doAuthRequest(t, http.MethodPatch, ts.URL+"/api/uploads/"+created.ID, strings.NewReader("efghij"), "test-secret-token", map[string]string{
		"Upload-Offset": "4",
	})
	defer p2.Body.Close()
	if p2.StatusCode != http.StatusOK {
		t.Fatalf("resume patch status = %d, want 200", p2.StatusCode)
	}
	var p2Body struct {
		Offset   int64  `json:"offset"`
		Complete bool   `json:"complete"`
		Path     string `json:"path"`
	}
	_ = json.NewDecoder(p2.Body).Decode(&p2Body)
	if !p2Body.Complete || p2Body.Offset != 10 {
		t.Fatalf("unexpected resume response: %+v", p2Body)
	}
	got, err := os.ReadFile(p2Body.Path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", p2Body.Path, err)
	}
	if string(got) != "abcdefghij" {
		t.Fatalf("got %q, want %q", string(got), "abcdefghij")
	}
}

func TestServerMaxFileSizeAndSanitization(t *testing.T) {
	srv, _, _ := newTestServer(t, 100, 50, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Exceeding MaxFileSize -> 413 Payload Too Large.
	tooBig := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", strings.NewReader(`{"filename":"big.zip","size":101}`), "test-secret-token", nil)
	tooBig.Body.Close()
	if tooBig.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("tooBig status = %d, want 413", tooBig.StatusCode)
	}

	// Non-positive size -> 400 Bad Request.
	zeroSize := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", strings.NewReader(`{"filename":"zero.txt","size":0}`), "test-secret-token", nil)
	zeroSize.Body.Close()
	if zeroSize.StatusCode != http.StatusBadRequest {
		t.Fatalf("zeroSize status = %d, want 400", zeroSize.StatusCode)
	}

	// Path traversal filename -> sanitized to evil.txt.
	trav := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", strings.NewReader(`{"filename":"../../evil.txt","size":4}`), "test-secret-token", nil)
	defer trav.Body.Close()
	if trav.StatusCode != http.StatusCreated {
		t.Fatalf("traversal create status = %d, want 201", trav.StatusCode)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(trav.Body).Decode(&created)

	getResp := doAuthRequest(t, http.MethodGet, ts.URL+"/api/uploads/"+created.ID, nil, "test-secret-token", nil)
	defer getResp.Body.Close()
	var meta struct {
		Filename string `json:"filename"`
	}
	_ = json.NewDecoder(getResp.Body).Decode(&meta)
	if meta.Filename != "evil.txt" {
		t.Fatalf("sanitized filename = %q, want %q", meta.Filename, "evil.txt")
	}

	// Reject "." / ".." / empty filename.
	for _, badName := range []string{"", ".", "..", "../.."} {
		body, _ := json.Marshal(map[string]any{"filename": badName, "size": 5})
		r := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", bytes.NewReader(body), "test-secret-token", nil)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad filename %q status = %d, want 400", badName, r.StatusCode)
		}
	}
}

func TestServerDeleteUpload(t *testing.T) {
	srv, _, dir := newTestServer(t, 1024, 512, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", strings.NewReader(`{"filename":"cancel.bin","size":10}`), "test-secret-token", nil)
	defer resp.Body.Close()
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)

	delResp := doAuthRequest(t, http.MethodDelete, ts.URL+"/api/uploads/"+created.ID, nil, "test-secret-token", nil)
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", delResp.StatusCode)
	}

	if _, err := os.Stat(filepath.Join(dir, ".partial", created.ID+".part")); !os.IsNotExist(err) {
		t.Fatalf("expected .part removed, err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".partial", created.ID+".meta.json")); !os.IsNotExist(err) {
		t.Fatalf("expected .meta.json removed, err = %v", err)
	}

	// Deleting again returns 404.
	delAgain := doAuthRequest(t, http.MethodDelete, ts.URL+"/api/uploads/"+created.ID, nil, "test-secret-token", nil)
	delAgain.Body.Close()
	if delAgain.StatusCode != http.StatusNotFound {
		t.Fatalf("second DELETE status = %d, want 404", delAgain.StatusCode)
	}
}

func TestServerCleanupExpiredPartials(t *testing.T) {
	srv, _, dir := newTestServer(t, 1024, 512, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	create := func(name string) string {
		r := doAuthRequest(t, http.MethodPost, ts.URL+"/api/uploads", strings.NewReader(`{"filename":"`+name+`","size":10}`), "test-secret-token", nil)
		defer r.Body.Close()
		var out struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&out)
		return out.ID
	}

	oldID := create("old.bin")
	freshID := create("fresh.bin")

	oldTime := time.Now().Add(-25 * time.Hour)
	for _, ext := range []string{".part", ".meta.json"} {
		p := filepath.Join(dir, ".partial", oldID+ext)
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatalf("Chtimes(%q): %v", p, err)
		}
	}

	if err := srv.CleanupExpiredPartials(time.Now()); err != nil {
		t.Fatalf("CleanupExpiredPartials() error = %v", err)
	}

	// Old partial should be removed.
	for _, ext := range []string{".part", ".meta.json"} {
		if _, err := os.Stat(filepath.Join(dir, ".partial", oldID+ext)); !os.IsNotExist(err) {
			t.Fatalf("expected %s%s to be deleted, err = %v", oldID, ext, err)
		}
	}

	// Fresh partial should remain.
	for _, ext := range []string{".part", ".meta.json"} {
		if _, err := os.Stat(filepath.Join(dir, ".partial", freshID+ext)); err != nil {
			t.Fatalf("expected %s%s to remain, err = %v", freshID, ext, err)
		}
	}
}

func TestServerSetUIHandler(t *testing.T) {
	srv, _, _ := newTestServer(t, 1024, 512, nil)
	srv.SetUIHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("upload-ui-ok"))
	}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unauthenticated GET / should succeed when UI handler is set.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "upload-ui-ok" {
		t.Fatalf("GET / body = %q, want %q", string(body), "upload-ui-ok")
	}
}

package upload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/msam/agy-remote-agent/internal/config"
)

// CompletedFile describes a successfully uploaded and finalized file on disk.
type CompletedFile struct {
	ID       string
	Filename string
	Path     string
	Size     int64
}

type uploadMeta struct {
	ID        string    `json:"id"`
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	Offset    int64     `json:"offset"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Server implements a resumable chunked HTTP upload server.
type Server struct {
	cfg        config.UploadConfig
	tokens     *TokenStore
	onComplete func(context.Context, CompletedFile)
	partialDir string

	uiMu      sync.RWMutex
	uiHandler http.Handler

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

// NewServer creates a Server, ensuring the upload directory and .partial subdirectory exist.
func NewServer(cfg config.UploadConfig, tokens *TokenStore, onComplete func(context.Context, CompletedFile)) (*Server, error) {
	if strings.TrimSpace(cfg.Dir) == "" {
		return nil, errors.New("upload dir must not be empty")
	}
	if tokens == nil {
		return nil, errors.New("token store must not be nil")
	}

	dir := filepath.Clean(cfg.Dir)
	partialDir := filepath.Join(dir, ".partial")
	if err := os.MkdirAll(partialDir, 0o755); err != nil {
		return nil, fmt.Errorf("create upload partial dir %q: %w", partialDir, err)
	}
	cfg.Dir = dir

	return &Server{
		cfg:        cfg,
		tokens:     tokens,
		onComplete: onComplete,
		partialDir: partialDir,
		locks:      make(map[string]*sync.Mutex),
	}, nil
}

// SetUIHandler sets an optional unauthenticated handler mounted at GET /.
func (s *Server) SetUIHandler(h http.Handler) {
	s.uiMu.Lock()
	s.uiHandler = h
	s.uiMu.Unlock()
}

// Handler returns the HTTP handler for the upload server.
func (s *Server) Handler() http.Handler {
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("POST /api/uploads", s.handleCreate)
	apiMux.HandleFunc("GET /api/uploads/{id}", s.handleGet)
	apiMux.HandleFunc("PATCH /api/uploads/{id}", s.handlePatch)
	apiMux.HandleFunc("DELETE /api/uploads/{id}", s.handleDelete)

	protectedAPI := s.tokens.Middleware(apiMux)

	rootMux := http.NewServeMux()
	rootMux.Handle("/api/uploads", protectedAPI)
	rootMux.Handle("/api/uploads/", protectedAPI)
	rootMux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		s.uiMu.RLock()
		h := s.uiHandler
		s.uiMu.RUnlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})

	return rootMux
}

// Run starts the HTTP server and periodic partial cleanup until ctx is canceled.
func (s *Server) Run(ctx context.Context) error {
	if err := s.CleanupExpiredPartials(time.Now()); err != nil {
		log.Printf("upload: initial partial cleanup failed: %v", err)
	}

	srv := &http.Server{
		Addr:              s.cfg.ListenAddr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutdownCtx)
			<-errCh
			return nil
		case err := <-errCh:
			return err
		case now := <-ticker.C:
			if err := s.CleanupExpiredPartials(now); err != nil {
				log.Printf("upload: partial cleanup failed: %v", err)
			}
		}
	}
}

// CleanupExpiredPartials removes .part and .meta.json pairs older than PartialTTL relative to now.
func (s *Server) CleanupExpiredPartials(now time.Time) error {
	if s.cfg.PartialTTL <= 0 {
		return nil
	}

	entries, err := os.ReadDir(s.partialDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	ids := make(map[string]struct{})
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		switch {
		case strings.HasSuffix(name, ".part"):
			ids[strings.TrimSuffix(name, ".part")] = struct{}{}
		case strings.HasSuffix(name, ".meta.json"):
			ids[strings.TrimSuffix(name, ".meta.json")] = struct{}{}
		}
	}

	for id := range ids {
		if !isValidID(id) {
			continue
		}
		unlock := s.lockID(id)
		partPath, metaPath := s.partialPaths(id)
		modTime, ok := latestPartialModTime(partPath, metaPath)
		if ok && now.Sub(modTime) > s.cfg.PartialTTL {
			_ = os.Remove(partPath)
			_ = os.Remove(metaPath)
		}
		unlock()
	}
	return nil
}

func latestPartialModTime(partPath, metaPath string) (time.Time, bool) {
	var latest time.Time
	var found bool
	for _, p := range []string{partPath, metaPath} {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !found || fi.ModTime().After(latest) {
			latest = fi.ModTime()
			found = true
		}
	}
	return latest, found
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 64*1024))
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json body")
		return
	}

	filename, ok := sanitizeFilename(req.Filename)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid filename")
		return
	}
	if req.Size <= 0 {
		writeJSONError(w, http.StatusBadRequest, "size must be greater than 0")
		return
	}
	if s.cfg.MaxFileSize > 0 && req.Size > s.cfg.MaxFileSize {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "file size exceeds max_file_size")
		return
	}

	id, err := newUploadID()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to generate upload id")
		return
	}

	partPath, metaPath := s.partialPaths(id)
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create partial file")
		return
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(partPath)
		writeJSONError(w, http.StatusInternalServerError, "failed to initialize partial file")
		return
	}

	now := time.Now().UTC()
	meta := uploadMeta{
		ID:        id,
		Filename:  filename,
		Size:      req.Size,
		Offset:    0,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := writeMeta(metaPath, meta); err != nil {
		_ = os.Remove(partPath)
		writeJSONError(w, http.StatusInternalServerError, "failed to write upload metadata")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         id,
		"offset":     int64(0),
		"chunk_size": s.cfg.ChunkSize,
	})
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isValidID(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid upload id")
		return
	}

	unlock := s.lockID(id)
	defer unlock()

	partPath, metaPath := s.partialPaths(id)
	meta, actualOffset, err := s.loadPartialState(partPath, metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSONError(w, http.StatusNotFound, "upload not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to read upload state")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":       meta.ID,
		"filename": meta.Filename,
		"size":     meta.Size,
		"offset":   actualOffset,
		"complete": false,
	})
}

func (s *Server) handlePatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isValidID(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid upload id")
		return
	}

	offsetHdr := strings.TrimSpace(r.Header.Get("Upload-Offset"))
	if offsetHdr == "" {
		writeJSONError(w, http.StatusBadRequest, "missing Upload-Offset header")
		return
	}
	reqOffset, err := strconv.ParseInt(offsetHdr, 10, 64)
	if err != nil || reqOffset < 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid Upload-Offset header")
		return
	}

	unlock := s.lockID(id)
	defer unlock()

	partPath, metaPath := s.partialPaths(id)
	meta, actualOffset, err := s.loadPartialState(partPath, metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSONError(w, http.StatusNotFound, "upload not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to read upload state")
		return
	}

	if reqOffset != actualOffset {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":  "offset mismatch",
			"offset": actualOffset,
		})
		return
	}

	remaining := meta.Size - actualOffset
	if remaining < 0 {
		writeJSONError(w, http.StatusConflict, "upload already exceeds expected size")
		return
	}

	maxAllowed := remaining
	if s.cfg.ChunkSize > 0 && s.cfg.ChunkSize*2 < maxAllowed {
		maxAllowed = s.cfg.ChunkSize * 2
	}
	if r.ContentLength > maxAllowed {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "chunk exceeds allowed size")
		return
	}

	f, err := os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to open partial file")
		return
	}

	written, copyErr := io.Copy(f, io.LimitReader(r.Body, maxAllowed))
	if copyErr == nil {
		var extra [1]byte
		extraN, _ := r.Body.Read(extra[:])
		if extraN > 0 {
			_ = f.Truncate(actualOffset)
			_ = f.Close()
			writeJSONError(w, http.StatusRequestEntityTooLarge, "chunk exceeds allowed size")
			return
		}
	}

	if closeErr := f.Close(); closeErr != nil && copyErr == nil {
		copyErr = closeErr
	}

	newOffset := actualOffset + written
	meta.Offset = newOffset
	meta.UpdatedAt = time.Now().UTC()

	if copyErr != nil {
		_ = writeMeta(metaPath, meta)
		writeJSONError(w, http.StatusInternalServerError, "failed while writing chunk")
		return
	}

	if newOffset == meta.Size {
		finalPath := s.finalFilePath(meta.Filename, meta.ID)
		if err := os.Rename(partPath, finalPath); err != nil {
			_ = writeMeta(metaPath, meta)
			writeJSONError(w, http.StatusInternalServerError, "failed to finalize uploaded file")
			return
		}
		_ = os.Remove(metaPath)

		if s.onComplete != nil {
			s.onComplete(r.Context(), CompletedFile{
				ID:       meta.ID,
				Filename: meta.Filename,
				Path:     finalPath,
				Size:     meta.Size,
			})
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"id":       meta.ID,
			"offset":   newOffset,
			"complete": true,
			"path":     finalPath,
		})
		return
	}

	if err := writeMeta(metaPath, meta); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to update upload metadata")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":       meta.ID,
		"offset":   newOffset,
		"complete": false,
	})
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isValidID(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid upload id")
		return
	}

	unlock := s.lockID(id)
	defer unlock()

	partPath, metaPath := s.partialPaths(id)
	existed := false
	for _, p := range []string{partPath, metaPath} {
		if err := os.Remove(p); err == nil {
			existed = true
		} else if !os.IsNotExist(err) {
			writeJSONError(w, http.StatusInternalServerError, "failed to delete partial upload")
			return
		}
	}

	if !existed {
		writeJSONError(w, http.StatusNotFound, "upload not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) lockID(id string) func() {
	s.locksMu.Lock()
	mu, ok := s.locks[id]
	if !ok {
		mu = &sync.Mutex{}
		s.locks[id] = mu
	}
	s.locksMu.Unlock()

	mu.Lock()
	return mu.Unlock
}

func (s *Server) partialPaths(id string) (partPath, metaPath string) {
	return filepath.Join(s.partialDir, id+".part"), filepath.Join(s.partialDir, id+".meta.json")
}

func (s *Server) loadPartialState(partPath, metaPath string) (uploadMeta, int64, error) {
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return uploadMeta{}, 0, err
	}
	var meta uploadMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return uploadMeta{}, 0, err
	}
	fi, err := os.Stat(partPath)
	if err != nil {
		return uploadMeta{}, 0, err
	}
	return meta, fi.Size(), nil
}

func (s *Server) finalFilePath(filename, id string) string {
	stamp := time.Now().UTC().Format("20060102-150405")
	candidate := filepath.Join(s.cfg.Dir, stamp+"-"+filename)
	if _, err := os.Stat(candidate); err == nil {
		shortID := id
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		candidate = filepath.Join(s.cfg.Dir, stamp+"-"+shortID+"-"+filename)
	}
	return candidate
}

func writeMeta(metaPath string, meta uploadMeta) error {
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return os.WriteFile(metaPath, data, 0o644)
}

func newUploadID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func isValidID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		isLower := r >= 'a' && r <= 'f' || r >= 'g' && r <= 'z'
		isUpper := r >= 'A' && r <= 'Z'
		isDigit := r >= '0' && r <= '9'
		if !isLower && !isUpper && !isDigit && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

func sanitizeFilename(name string) (string, bool) {
	normalized := strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	base := filepath.Base(filepath.FromSlash(normalized))
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return "", false
	}

	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if isAlphaNum || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}

	cleaned := b.String()
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "", false
	}
	return cleaned, true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

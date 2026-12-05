# VPS Workflow & Resumable Large File Upload Design

**Date:** 2026-12-05
**Project:** `agy-telegram` (`agy-remote-agent`)
**Status:** Approved for implementation planning

## 1. Problem & Goal

Telegram Bot API limits bot file downloads to ~20 MB, which blocks sending large files (~200 MB+ datasets, archives, SQL dumps, or media) to a VPS-hosted `agy-telegram` instance for coding tasks.

The goal is to add an efficient, secure, resumable large-file upload workflow integrated directly into `agy-telegram`:
- Works from anywhere (including smartphones on unstable mobile networks).
- Displays real-time upload progress and supports pause, auto-retry, and resume/continue across disconnects or page refreshes.
- Keeps the single-binary Go deployment model for Ubuntu VPS (`systemd` + Cloudflare Tunnel or Tailscale).
- Stores completed files in a centralized upload directory and notifies the user in Telegram with the ready-to-use file path.

## 2. Architecture & VPS Deployment Workflow

### 2.1 Single-Binary Embedded HTTP Server
`agy-telegram` runs an optional `net/http` server (`internal/upload`) in a goroutine alongside the Telegram bot, sharing the same root `context.Context` for graceful shutdown in `cmd/agy-telegram/main.go`.
- By default, the HTTP server binds only to `127.0.0.1:8080` so no raw port needs to be exposed on the VPS firewall.
- Static web UI assets are embedded into the Go binary via `//go:embed` (single self-contained HTML/CSS/JS file, no Node.js/npm build step).

### 2.2 Tunneling & HTTPS
Because the HTTP server listens on `127.0.0.1:8080`, external HTTPS access from smartphones is provided by a tunnel:
- **Cloudflare Tunnel (`cloudflared`)** — recommended when accessing from any smartphone browser via a custom subdomain (e.g., `https://upload.example.com -> http://127.0.0.1:8080`). Because uploads use 5 MB chunks, every request stays well below Cloudflare's 100 MB per-request body limit while supporting 200 MB–2 GB+ files.
- **Tailscale Serve/Funnel** — zero-domain alternative for personal devices on a Tailscale tailnet.

### 2.3 Configuration (`config.yaml` / `internal/config`)
Add an optional `upload` section to `config.yaml`:

```yaml
upload:
  enabled: true
  listen_addr: "127.0.0.1:8080"
  public_url: "https://upload.example.com"
  dir: "/opt/agy-telegram/uploads"
  auth_token: ""           # Optional static token/PIN for direct browser access
  max_file_size: "500MB"   # Human-readable size limit (e.g. 500MB, 2GB)
  chunk_size: "5MB"        # Recommended chunk size advertised to UI
  token_ttl: "30m"         # TTL for /upload ephemeral links
  partial_ttl: "24h"       # Age after which abandoned .part files are deleted
```

Defaults when `upload.enabled` is `true`:
- `listen_addr`: `127.0.0.1:8080`
- `dir`: `<temp_dir>/uploads`
- `max_file_size`: `500MB`
- `chunk_size`: `5MB`
- `token_ttl`: `30m`
- `partial_ttl`: `24h`

Environment variable overrides: `UPLOAD_AUTH_TOKEN`, `UPLOAD_PUBLIC_URL`, `UPLOAD_LISTEN_ADDR`.

## 3. Authentication & Telegram Integration

### 3.1 Dual Authentication (Fail-Closed)
Every `/api/uploads*` request requires a valid token provided via `Authorization: Bearer <token>` or `?t=<token>` (for initial link opening, which the UI exchanges into `sessionStorage`/`localStorage` and sends as a Bearer header on API calls):
1. **Ephemeral Token via `/upload`:** Running `/upload` in Telegram (restricted to `allowed_user_id`) generates a 32-byte cryptographically random URL-safe token stored in-memory with `token_ttl` (default 30m). The bot replies with a clickable URL `<public_url>/?t=<token>` (or instructions with `listen_addr` if `public_url` is empty).
2. **Static `auth_token`:** Configured in `config.yaml` for direct bookmark access from a smartphone. The UI prompts for the token if none is stored and saves it in `localStorage`.
3. **Validation:** Checked using `crypto/subtle.ConstantTimeCompare`. If `upload.enabled` is `true` and `auth_token` is empty, only active `/upload` ephemeral tokens are accepted.

### 3.2 Completion Notification
When the final chunk completes and the file is atomically moved into `upload.dir`, the upload server invokes an `OnComplete(ctx, CompletedFile)` callback wired to `internal/telegram`. The bot sends a message to `allowed_user_id` containing:
- Sanitized filename and formatted file size (e.g., `dataset.zip (204.2 MB)`).
- Full absolute path on the VPS in monospace (e.g., `` `/opt/agy-telegram/uploads/20261205-181500-dataset.zip` ``) so the user can immediately reference it in an `agy` coding prompt.

## 4. Resumable Chunked Upload Protocol & Storage

### 4.1 Directory Layout
- `<upload.dir>/` — completed files, named `<YYYYMMDD-HHMMSS>-<sanitized_filename>`.
- `<upload.dir>/.partial/` — in-progress `<upload_id>.part` binary data and `<upload_id>.meta.json` metadata (`id`, `filename`, `size`, `offset`, `created_at`, `updated_at`).

### 4.2 HTTP Endpoints
- `GET /` — Serves the embedded mobile-friendly upload web UI.
- `POST /api/uploads` — Initializes an upload session.
  - Request JSON: `{ "filename": "archive.zip", "size": 209715200 }`
  - Validates `size > 0 && size <= max_file_size`, sanitizes `filename` (`filepath.Base` + safe character whitelist, rejecting empty/traversal names), creates `<id>.part` and `<id>.meta.json`.
  - Response `201 Created`: `{ "id": "<uuid>", "offset": 0, "chunk_size": 5242880 }`
- `GET /api/uploads/{id}` — Queries current upload state for resume/continue.
  - Response `200 OK`: `{ "id": "<uuid>", "filename": "...", "size": ..., "offset": <bytes_on_disk>, "complete": false }`
- `PATCH /api/uploads/{id}` — Appends a chunk at `Upload-Offset`.
  - Headers: `Upload-Offset: <int64>`, `Content-Type: application/offset+octet-stream`.
  - Server acquires per-upload mutex, verifies `Upload-Offset == actualFileSize`. On mismatch, returns `409 Conflict` with `{ "offset": <actualFileSize> }` so the client can resync and continue.
  - Streams request body directly to `.part` with `io.LimitReader` (bounded by remaining bytes and `chunk_size * 2` max per request) so memory usage stays constant and minimal regardless of total file size.
  - Updates `.meta.json` `offset` and `updated_at`.
  - When `new_offset == total_size`, closes the file, atomically renames `.part` to `<upload.dir>/<timestamp>-<sanitized_filename>`, deletes `.meta.json`, triggers `OnComplete`, and returns `200 OK` with `{ "id": "...", "offset": ..., "complete": true, "path": "..." }`.
- `DELETE /api/uploads/{id}` — Cancels an in-progress upload and removes `.part` and `.meta.json`.

### 4.3 Housekeeping
On startup and periodically (every 1 hour), a background ticker scans `<upload.dir>/.partial/` and removes `.part` / `.meta.json` pairs older than `partial_ttl` (24h).

## 5. Mobile Web UI & Resilience

The embedded web page (`internal/upload/web/index.html`) uses responsive mobile-first CSS and vanilla JavaScript:
- **Token handling:** Reads `?t=` from URL on load (storing in `sessionStorage` and cleaning URL via `history.replaceState`), or prompts for `auth_token` (persisted in `localStorage`).
- **File selection & resume detection:** Computes a local fingerprint (`filename + ":" + size + ":" + lastModified`) and stores active `{ id, offset }` in `localStorage`. If the user refreshes or closes the browser tab and re-selects the same file, the UI queries `GET /api/uploads/{id}` and offers **Continue Upload** from the saved byte offset.
- **Live progress:** Displays progress bar (`%`), `uploaded MB / total MB`, current transfer speed (`MB/s`), estimated time remaining (ETA), and state badge (`Uploading`, `Paused`, `Reconnecting...`, `Completed`).
- **Controls:** **Pause** (aborts current `fetch` via `AbortController` without deleting server state), **Continue** (queries `GET /api/uploads/{id}` then resumes `PATCH`), and **Cancel** (calls `DELETE /api/uploads/{id}`).
- **Auto-retry:** On network error or `5xx`, retries with exponential backoff (1s, 2s, 4s, 8s, max 30s) after querying `GET /api/uploads/{id}` for the exact server offset.

## 6. Testing & Documentation

- **Unit & Integration Tests (`internal/upload/server_test.go`, `internal/config/config_test.go`, `internal/telegram/bot_test.go`):**
  - Config parsing & defaults for `upload` block and byte-size parsing (`500MB`, `2GB`).
  - Auth rejection (`401`) without token, acceptance for ephemeral `/upload` token (with expiry check) and static `auth_token`.
  - Full multi-chunk upload flow via `httptest.Server`, verifying final file bytes, sanitized filename, and `OnComplete` notification payload.
  - Resume after partial upload (`GET` offset check + `PATCH` continuation) and `409 Conflict` offset mismatch handling.
  - Size limit enforcement (`413 Payload Too Large`), path traversal rejection, `DELETE` cancellation, and expired `.partial` cleanup.
  - Telegram `/upload` command handler test verifying link generation and `allowed_user_id` enforcement.
- **Deployment Docs:** Update `README.md` with VPS + `cloudflared` / Tailscale setup instructions and `config.example.yaml` with commented `upload:` settings.

# Design Spec: `agy-telegram` Remote Agent

**Date:** 2026-12-04  
**Status:** Approved for Planning  
**Target Platform:** Cross-platform (Windows & Linux), single Go binary  

---

## 1. Overview & Goals

`agy-telegram` is a Go service that bridges a local `agy-cli` (`agy`) installation with a private Telegram Bot so a single authorized user can perform interactive "vibe coding" from Telegram on mobile or desktop.

### Core Requirements
- **Single-User Security:** Only one whitelisted Telegram `UserID` can interact with the bot.
- **Full Interactive Vibe Coding:**
  - Real-time streaming of agent responses, tool calls, and status updates.
  - Interactive tool/command permission approvals (`Allow`, `Always Allow`, `Reject`) via Telegram inline keyboard buttons.
  - Workspace switching via favorite project buttons (`/projects`) and ad-hoc directory switching (`/cd <path>`).
  - Conversation lifecycle management (`/new`, `/resume`, `/stop`, `/status`).
  - Runtime controls (`/mode` for `plan` / `accept-edits` / `auto`, `/model` switching).
  - Support for text prompts and file/image attachments.
- **Zero Public Exposure:** Uses Telegram Long Polling; no public domain, webhook, or inbound firewall port is required.

### Non-Goals (Initial Version)
- Multi-user authentication, role-based access control, or shared team bots.
- Simultaneous parallel agent turns in a single DM chat (structure is keyed by `chatID`/`threadID` to allow future Forum Topic parallelism without rewriting core packages).

---

## 2. Architecture

The bot runs as a single Go binary (cross-compilable for Windows and Linux) that spawns and manages `agy acp --stdio` as a child process, communicating over bidirectional NDJSON (JSON-RPC 2.0) via `stdin`/`stdout`.

```
+-------------------+      Long Polling      +--------------------+
|   Telegram API    | <====================> |  telegram adapter  |
+-------------------+                        +---------+----------+
                                                       |
                                                       v
+-------------------+                        +--------------------+
|   config / fs     | ---------------------> | session coordinator|
+-------------------+                        +----+----------+----+
                                                  |          |
                                    JSON-RPC      |          | CLI fallback
                                    (stdio)       v          v
                                             +--------+  +---------+
                                             |  acp   |  | history |
                                             | client |  | lookup  |
                                             +---+----+  +----+----+
                                                 |            |
                                                 v            v
                                           [ agy acp ]  [ agy conversations ]
```

### Package Breakdown

1. **`internal/config`**
   - Loads configuration from a YAML/JSON file (e.g., `config.yaml`) with environment variable overrides (`TELEGRAM_BOT_TOKEN`, `ALLOWED_USER_ID`, `AGY_PATH`). Defaults to resolving `agy` via `exec.LookPath` on `$PATH` (no hardcoded `.exe`).
   - Holds the list of favorite workspaces (`name` + `path`), default execution mode, permission timeout, and optional temp directory for downloaded attachments.
   - Validates workspace paths on startup and during `/cd <path>` using OS-agnostic `filepath` helpers (checks existence and directory status).

2. **`internal/acp`**
   - Manages the `agy acp --stdio` child process lifecycle (spawn, `initialize` handshake, graceful shutdown, crash detection, and OS-specific force-kill fallback via build tags if needed).
   - Implements JSON-RPC 2.0 request/response correlation over NDJSON `stdin`/`stdout` with thread-safe concurrent writes and a dedicated reader loop.
   - Exposes typed methods: `NewSession`, `LoadSession`, `Prompt`, `Cancel`, `SetMode`, `SetModel`.
   - Emits incoming server notifications (`session/update`) and server-to-client requests (`session/request_permission`) via Go channels/callbacks.

3. **`internal/session`**
   - Coordinates active state keyed by `SessionKey{ChatID, ThreadID}`.
   - Tracks current workspace path, active `sessionID`, current mode/model, `isRunning` turn guard, and pending permission requests (`requestID -> response channel`).
   - Routes `acp` streaming updates and permission requests to the `telegram` UI adapter.
   - Cleans up temporary attachment files after a prompt completes or is cancelled.

4. **`internal/telegram`**
   - Wraps the Telegram Bot API using long polling.
   - Enforces the `ALLOWED_USER_ID` whitelist middleware on every message, media upload, and callback query before any handler executes.
   - Routes slash commands (`/start`, `/projects`, `/cd`, `/new`, `/resume`, `/mode`, `/model`, `/stop`, `/status`, `/help`), plain text prompts, and photo/document uploads.
   - Implements a **debounced streaming message editor** (~1.2s interval) that batches incremental text/tool updates, splits messages exceeding 4096 characters into sequential messages, and falls back to plain text if Telegram Markdown parsing fails.

5. **`internal/history`**
   - Queries saved conversations via `agy conversations list` (or ACP `session/list` if exposed by the installed `agy` build) and parses them into a clean list for the `/resume` inline keyboard.

---

## 3. Data Flows

### 3.1 Prompt & Streaming Response
1. User sends a text message (or photo/document with optional caption).
2. Auth middleware verifies `From.ID == ALLOWED_USER_ID`.
3. `session` checks the single-turn guard: if a turn is already running, the bot replies with a short notice suggesting `/stop`.
4. If media is attached, `telegram` downloads it to a session-scoped temp directory and passes the file reference/path in the prompt.
5. If no `sessionID` is active for the current workspace, `session` calls `acp.NewSession(workspacePath)`.
6. Bot sends an initial placeholder message (`⏳ Processing...`) and launches `acp.Prompt(...)` asynchronously so the bot remains responsive to `/stop` and permission callbacks.
7. As `session/update` notifications arrive (agent text deltas, tool call start/completion, plan updates), the stream buffer updates and triggers debounced `editMessageText` calls.
8. When the buffer exceeds 4096 characters, the current message is finalized at a clean boundary and a new message is sent for the remainder.
9. Upon turn completion (or cancellation), a final flush is sent immediately and temporary attachments are removed.

### 3.2 Interactive Permission Request
1. During a turn, `agy acp` sends a JSON-RPC request `session/request_permission` containing the tool/action summary and available decision options.
2. `session` registers a pending entry (`requestID -> chan PermissionDecision`) and asks `telegram` to send a separate message with inline buttons corresponding to the ACP options (e.g., `Allow Once`, `Allow Always`, `Reject`).
3. The `acp` handler blocks on the decision channel or a configurable timeout (default: 10 minutes).
4. When the user taps a button, `telegram` validates `ALLOWED_USER_ID`, looks up `requestID`, sends the decision on the channel, and edits the button message to show the final decision (`✅ Allowed` / `❌ Rejected`).
5. If the timeout expires first, `session` sends a reject/cancel decision to `acp` and edits the message to `⌛ Expired`.

### 3.3 Workspace & Session Commands
- `/projects`: Sends an inline keyboard of configured favorite workspaces. Tapping one switches the active workspace and starts a fresh session (or confirms switch).
- `/cd <path>`: Validates that `<path>` exists and is a directory on the local machine, switches the active workspace, and clears the current `sessionID` so the next prompt starts in the new directory.
- `/new`: Resets `sessionID` so the next prompt creates a fresh conversation in the current workspace.
- `/resume`: Fetches recent conversations via `history` and presents them as inline buttons; tapping one calls `acp.LoadSession(sessionID)`.
- `/mode`: Displays inline buttons (`plan`, `accept-edits`, `auto`) and calls `acp.SetMode`.
- `/model`: Displays configured/available models as inline buttons and calls `acp.SetModel`.
- `/stop`: Calls `acp.Cancel(sessionID)` to interrupt the active turn.
- `/status`: Reports current workspace, `sessionID`, mode, model, turn state (`idle`/`running`), and `agy acp` process health.

---

## 4. Security & Error Handling

### Security
- **Strict Whitelist:** All Telegram updates where `UserID != ALLOWED_USER_ID` are silently dropped (logged at debug/warn level without echoing any info to the sender).
- **Secret Protection:** `TELEGRAM_BOT_TOKEN` is never logged or echoed in Telegram messages. `config.yaml` / `.env` are excluded via `.gitignore`; only `config.example.yaml` is committed.
- **Safe Defaults:** `--dangerously-skip-permissions` is never enabled by default. All tool permissions flow through `session/request_permission` unless the user explicitly switches `/mode` to `auto`.

### Error Handling & Resilience
- **ACP Process Crash:** If `agy acp` exits unexpectedly, all pending turns and permission channels are closed with an error, the user is notified in Telegram, and the next user action lazily respawns `agy acp` (attempting `session/load` on the last `sessionID` if available).
- **Telegram Rate Limits:** The debouncer limits edits to ~1 per 1.2s per message and honors Telegram `retry_after` responses on HTTP 429.
- **Graceful Shutdown:** On `SIGINT`/`SIGTERM`, the bot stops polling, cancels any active turn, closes `agy acp` stdin cleanly, and waits briefly before exiting.

---

## 5. Testing Strategy

1. **Protocol Verification (Pre-Implementation):** Run `agy.EXE acp --stdio` locally to capture and verify exact JSON-RPC method names and payload schemas.
2. **Unit Tests (`go test ./...`):**
   - `internal/acp`: Use `io.Pipe` to mock `agy acp` stdio and test `initialize`, request/response ID matching, streaming `session/update`, `session/request_permission` round-trip, `session/cancel`, and unexpected EOF/crash handling.
   - `internal/telegram`: Test auth whitelist middleware, >4096-character message splitting, Markdown fallback, and debounce batching.
   - `internal/config` & `internal/session`: Test `/cd` path validation, favorite workspace lookup, single-turn concurrency guard, and permission timeout expiration.
3. **Manual Smoke Test:** Run the compiled binary against a test Telegram bot and a scratch workspace to verify end-to-end streaming, inline permission buttons, `/projects`, `/cd`, `/resume`, and `/stop`.

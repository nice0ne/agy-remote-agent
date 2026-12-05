# agy-telegram

Remote Telegram bridge for `agy-cli` (`agy acp --stdio`) enabling interactive vibe coding from Telegram on Windows, Linux, and macOS.

## Prerequisites

- `agy` CLI installed and available in `PATH` (or configured via `agy_path` in `config.yaml`)
- A Telegram Bot Token (from [@BotFather](https://t.me/BotFather)) and your numeric Telegram User ID
- **Go 1.27+** (only required if building from source)

## Installation

### Option 1: Download a Prebuilt Release
Download the binary for your OS/architecture from the [GitHub Releases](../../releases) page:
- `agy-telegram-linux-amd64` / `agy-telegram-linux-arm64`
- `agy-telegram-windows-amd64.exe`
- `agy-telegram-darwin-amd64` / `agy-telegram-darwin-arm64`

### Option 2: Build from Source
```bash
go build -o agy-telegram ./cmd/agy-telegram
```

Cross-compile for Linux (`amd64`) from Windows PowerShell:
```powershell
$env:GOOS="linux"; $env:GOARCH="amd64"; go build -o agy-telegram-linux ./cmd/agy-telegram
```

## Configuration

1. Copy `config.example.yaml` to `config.yaml`:
   ```bash
   cp config.example.yaml config.yaml
   ```
2. Edit `config.yaml` with your settings:
   - `telegram_bot_token`: Bot token from `@BotFather`
   - `allowed_user_id`: Your numeric Telegram user ID (only this user can interact with the bot)
   - `agy_path`: Optional path to the `agy` binary (defaults to `agy` on `PATH`)
   - `default_mode`: `plan`, `accept-edits`, or `auto`
   - `default_model`: Optional default model name
   - `permission_timeout`: Timeout for interactive permission prompts (e.g. `10m`)
   - `temp_dir`: Optional directory for temporary files (defaults to `<os.TempDir>/agy-telegram`)
   - `models`: List of selectable model names
   - `workspaces`: List of `{ name, path }` entries for your project directories

3. Run the bridge:
   ```bash
   ./agy-telegram -config config.yaml
   ```

## Telegram Commands

- `/start`, `/help` — Show help and available commands
- `/projects` — List configured workspaces
- `/cd` — Switch active workspace
- `/new` — Start a new session
- `/resume` — Resume a previous session
- `/mode` — Switch permission mode (`plan`, `accept-edits`, `auto`)
- `/model` — Switch model
- `/stop` — Stop the active run/session
- `/status` — Show current session status
- `/skills` — List or invoke available skills
- `/learn` — Save or manage learned instructions
- `/upload` — Generate a temporary upload link for large files

## Ubuntu Systemd Deployment

To install and run `agy-telegram-linux` as a systemd service on Ubuntu (as root), place `agy-telegram-linux` and `config.yaml` in the repo root and run:

```bash
chmod +x deploy/install-ubuntu-service.sh
./deploy/install-ubuntu-service.sh
```

This installs the binary and config to `/opt/agy-telegram`, copies `deploy/agy-telegram.service` to `/etc/systemd/system/agy-telegram.service`, and enables/starts the service.

## Large File Uploads (VPS + Tunnel)

Telegram's Bot API caps bot file downloads at ~20 MB. To send larger files (e.g. 200 MB+ archives, videos, SQL dumps, or datasets) from a smartphone or browser to your VPS, `agy-telegram` includes a built-in resumable chunked HTTP upload server with:

- **Mobile-friendly web UI** embedded directly in the binary (no extra dependencies)
- **Live progress** (`%`, `MB / Total MB`, transfer speed `MB/s`, ETA)
- **Pause, Continue & Auto-Retry** on unstable mobile networks, plus resume across browser refreshes
- **Cloudflare-compatible 5 MB chunks** (supports 200 MB–2 GB+ files well below Cloudflare's 100 MB per-request limit)
- **Centralized storage & Telegram notification** with the saved VPS file path once complete

### Option A: Auto-Generated Cloudflare Quick Tunnel (Zero Domain)

If you don't have a custom domain, `agy-telegram` can automatically launch `cloudflared` and capture the generated `https://*.trycloudflare.com` URL for `/upload`:

1. Install `cloudflared` on your VPS (Linux `amd64`):
   ```bash
   curl -L https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64 -o /usr/local/bin/cloudflared
   chmod +x /usr/local/bin/cloudflared
   ```
2. Enable `upload` and `cloudflared` in `config.yaml` (leave `public_url` empty):
   ```yaml
   upload:
     enabled: true
     cloudflared: true
     listen_addr: "127.0.0.1:8080"
     max_file_size: "500MB"
     chunk_size: "5MB"
     token_ttl: "30m"
     partial_ttl: "24h"
   ```
3. Start `agy-telegram`. Once `cloudflared` connects (~2–4 seconds), `/upload` in Telegram will automatically return the live `https://<random>.trycloudflare.com/?t=<token>` link.

### Option B: Static URL (Named Cloudflare Tunnel or Tailscale)

For a permanent URL across restarts, keep `listen_addr` bound to `127.0.0.1:8080`, set `cloudflared: false`, and configure `public_url` in `config.yaml`:

- **Named Cloudflare Tunnel** (with your own domain in Cloudflare DNS):
  Point your tunnel ingress to `http://127.0.0.1:8080` and set `public_url: "https://upload.example.com"`.
- **Tailscale Serve / Funnel** (no domain required):
  ```bash
  tailscale serve --bg http://127.0.0.1:8080
  # or `tailscale funnel --bg http://127.0.0.1:8080` for public internet access
  ```
  Set `public_url` to your `https://<node>.<tailnet>.ts.net` URL.

> **Optional settings & overrides:** `upload.dir` defaults to `<temp_dir>/uploads`; `upload.auth_token` enables an optional static PIN/token for direct browser bookmarks. Environment overrides `UPLOAD_AUTH_TOKEN`, `UPLOAD_PUBLIC_URL`, and `UPLOAD_LISTEN_ADDR` are also supported.

### Workflow

1. Run `/upload` in Telegram to receive a temporary authenticated upload link.
2. Open the link on your smartphone and select your file (if your connection drops or you pause, tap **Continue** to resume from the last saved chunk).
3. When the upload finishes, the bot posts the saved VPS file path in Telegram so you can immediately reference it in your `agy` coding prompt.

## Development & Releases

Run the test suite:
```bash
go test ./...
```

Releases are automated via `.github/workflows/release.yml`. Pushing a `v*` tag (or running the workflow manually from GitHub Actions) runs `go test ./...`, cross-compiles all 5 target binaries, generates `checksums.txt`, and publishes a GitHub Release:

```bash
git tag v0.1.0
git push origin v0.1.0
```

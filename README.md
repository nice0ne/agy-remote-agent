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

Telegram's Bot API caps bot file downloads at ~20 MB. To send larger files (e.g. 200 MB+ archives, videos, or datasets) from a phone or browser to your VPS, `agy-telegram` includes a built-in resumable chunked HTTP upload server with progress tracking, pause/continue, and automatic retry.

### 1. Enable in `config.yaml`

```yaml
upload:
  enabled: true
  listen_addr: "127.0.0.1:8080"
  public_url: "https://upload.example.com" # Your tunnel URL
  max_file_size: "500MB"
  chunk_size: "5MB"
  token_ttl: "30m"
  partial_ttl: "24h"
```

### 2. Expose `127.0.0.1:8080` Securely

Keep `listen_addr` bound to `127.0.0.1:8080` and expose it over HTTPS using a tunnel:

- **Cloudflare Tunnel**:
  ```bash
  cloudflared tunnel --url http://127.0.0.1:8080
  ```
  (Or configure a named tunnel pointing to `http://127.0.0.1:8080` and set `public_url` to your custom domain.)

- **Tailscale Serve / Funnel**:
  ```bash
  tailscale serve https / http://127.0.0.1:8080
  ```
  (Or `tailscale funnel` if you need public internet access outside your tailnet.)

### 3. Workflow

1. Run `/upload` in Telegram to receive a temporary, single-use upload link.
2. Open the link on your phone or browser and select your file (uploads automatically resume from the last chunk if your mobile signal drops).
3. Once complete, the bot posts the saved VPS file path in Telegram, ready to reference in `agy`.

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

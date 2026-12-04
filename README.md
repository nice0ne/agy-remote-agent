# agy-telegram

Remote Telegram bridge for `agy-cli` (`agy acp --stdio`) enabling interactive vibe coding from Telegram on Windows and Linux.

## Setup

1. Copy `config.example.yaml` to `config.yaml` and fill in `telegram_bot_token`, `allowed_user_id`, and `workspaces`.
2. Build and run:
   ```bash
   go build -o agy-telegram ./cmd/agy-telegram
   ./agy-telegram -config config.yaml
   ```
3. Cross-compile for Linux from Windows PowerShell:
   ```powershell
   $env:GOOS="linux"; $env:GOARCH="amd64"; go build -o agy-telegram-linux ./cmd/agy-telegram
   ```

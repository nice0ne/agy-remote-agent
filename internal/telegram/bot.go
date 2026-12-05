package telegram

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/msam/agy-remote-agent/internal/acp"
	"github.com/msam/agy-remote-agent/internal/config"
	"github.com/msam/agy-remote-agent/internal/history"
	"github.com/msam/agy-remote-agent/internal/session"
	"github.com/msam/agy-remote-agent/internal/skills"
	"github.com/msam/agy-remote-agent/internal/upload"
)

type streamView struct {
	debouncer *Debouncer
	msgIDs    []int
	lastSent  []string
}

type Bot struct {
	cfg          *config.Config
	api          *tgbotapi.BotAPI
	lister       history.Lister
	mgr          *session.Manager
	mu           sync.Mutex
	streams         map[session.SessionKey]*streamView
	uploadTokens    *upload.TokenStore
	uploadPublicURL string
}

func NewBot(cfg *config.Config, lister history.Lister, clientFactory func(ctx context.Context, cwd string) (acp.Client, error)) (*Bot, error) {
	api, err := tgbotapi.NewBotAPI(cfg.TelegramBotToken)
	if err != nil {
		msg := err.Error()
		if cfg.TelegramBotToken != "" {
			msg = strings.ReplaceAll(msg, cfg.TelegramBotToken, "[REDACTED]")
		}
		return nil, fmt.Errorf("init telegram bot: %s", msg)
	}
	b := &Bot{
		cfg:     cfg,
		api:     api,
		lister:  lister,
		streams: make(map[session.SessionKey]*streamView),
	}
	b.mgr = session.NewManager(cfg, clientFactory, b)
	return b, nil
}

func isAuthorized(userID, allowed int64) bool {
	return userID != 0 && userID == allowed
}

func (b *Bot) Run(ctx context.Context) error {
	u := tgbotapi.NewUpdate(0)
	u.Timeout = 30
	updates := b.api.GetUpdatesChan(u)

	for {
		select {
		case <-ctx.Done():
			b.api.StopReceivingUpdates()
			return nil
		case upd, ok := <-updates:
			if !ok {
				return nil
			}
			b.handleUpdate(ctx, upd)
		}
	}
}

func (b *Bot) handleUpdate(ctx context.Context, upd tgbotapi.Update) {
	if upd.CallbackQuery != nil {
		if upd.CallbackQuery.From == nil || !isAuthorized(upd.CallbackQuery.From.ID, b.cfg.AllowedUserID) {
			return
		}
		b.handleCallback(ctx, upd.CallbackQuery)
		return
	}
	if upd.Message == nil || upd.Message.From == nil {
		return
	}
	if !isAuthorized(upd.Message.From.ID, b.cfg.AllowedUserID) {
		return
	}
	b.handleMessage(ctx, upd.Message)
}

func (b *Bot) handleMessage(ctx context.Context, msg *tgbotapi.Message) {
	key := session.SessionKey{ChatID: msg.Chat.ID}
	if msg.IsCommand() {
		b.handleCommand(ctx, key, msg)
		return
	}

	var attachments []string
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		text = strings.TrimSpace(msg.Caption)
	}
	if len(msg.Photo) > 0 {
		largest := msg.Photo[len(msg.Photo)-1]
		if p, err := b.downloadFile(largest.FileID, "photo.jpg"); err == nil {
			attachments = append(attachments, p)
		}
	}
	if msg.Document != nil {
		if p, err := b.downloadFile(msg.Document.FileID, msg.Document.FileName); err == nil {
			attachments = append(attachments, p)
		}
	}
	if text == "" && len(attachments) == 0 {
		return
	}

	b.startStream(key)
	if err := b.mgr.SendPrompt(ctx, key, text, attachments); err != nil {
		b.sendText(key.ChatID, "⚠️ "+err.Error())
	}
}

func (b *Bot) handleCommand(ctx context.Context, key session.SessionKey, msg *tgbotapi.Message) {
	cmd := msg.Command()
	args := strings.TrimSpace(msg.CommandArguments())

	switch cmd {
	case "start", "help":
		b.sendText(key.ChatID, "Commands:\n/projects - Choose favorite workspace\n/cd <path> - Switch directory\n/new - Start new conversation\n/resume - Resume saved conversation\n/mode - Switch mode\n/model - Switch model\n/skills - List installed skills\n/learn [topic] - Save recent fix/workflow as a skill\n/upload - Get large-file upload link\n/stop - Cancel running turn\n/status - Show current state")
	case "projects":
		var rows [][]tgbotapi.InlineKeyboardButton
		for _, ws := range b.cfg.Workspaces {
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData("📁 "+ws.Name, "ws:"+ws.Name),
			))
		}
		if len(rows) == 0 {
			b.sendText(key.ChatID, "No favorite workspaces configured. Use /cd <path>.")
			return
		}
		m := tgbotapi.NewMessage(key.ChatID, "Select a workspace:")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
		_, _ = b.api.Send(m)
	case "cd":
		if err := b.mgr.SwitchWorkspace(key, args); err != nil {
			b.sendText(key.ChatID, "❌ "+err.Error())
			return
		}
		b.sendText(key.ChatID, "📁 Workspace switched to: "+args)
	case "new":
		if err := b.mgr.NewConversation(key); err != nil {
			b.sendText(key.ChatID, "❌ "+err.Error())
			return
		}
		b.sendText(key.ChatID, "🆕 Started new conversation.")
	case "resume":
		convs, err := b.lister.List(ctx, 8)
		if err != nil {
			b.sendText(key.ChatID, "❌ "+err.Error())
			return
		}
		var rows [][]tgbotapi.InlineKeyboardButton
		for _, c := range convs {
			label := c.Title
			if len(label) > 36 {
				label = label[:36] + "…"
			}
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData(label, "resume:"+c.ID),
			))
		}
		if len(rows) == 0 {
			b.sendText(key.ChatID, "No saved conversations found.")
			return
		}
		m := tgbotapi.NewMessage(key.ChatID, "Select conversation to resume:")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
		_, _ = b.api.Send(m)
	case "mode":
		rows := [][]tgbotapi.InlineKeyboardButton{
			{
				tgbotapi.NewInlineKeyboardButtonData("plan", "mode:plan"),
				tgbotapi.NewInlineKeyboardButtonData("accept-edits", "mode:accept-edits"),
				tgbotapi.NewInlineKeyboardButtonData("auto", "mode:auto"),
			},
		}
		m := tgbotapi.NewMessage(key.ChatID, "Select execution mode:")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
		_, _ = b.api.Send(m)
	case "model":
		if len(b.cfg.Models) == 0 {
			b.sendText(key.ChatID, "No models configured in config.yaml.")
			return
		}
		var rows [][]tgbotapi.InlineKeyboardButton
		for _, mdl := range b.cfg.Models {
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData(mdl, "model:"+mdl),
			))
		}
		m := tgbotapi.NewMessage(key.ChatID, "Select model:")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
		_, _ = b.api.Send(m)
	case "stop":
		if err := b.mgr.CancelTurn(ctx, key); err != nil {
			b.sendText(key.ChatID, "⚠️ "+err.Error())
			return
		}
		b.sendText(key.ChatID, "🛑 Cancellation requested.")
	case "status":
		st := b.mgr.Status(key)
		b.sendText(key.ChatID, fmt.Sprintf("Workspace: %s\nSession: %s\nMode: %s\nModel: %s\nRunning: %v\nACP Connected: %v",
			st.Workspace, st.SessionID, st.Mode, st.Model, st.Running, st.Connected))
	case "skills":
		st := b.mgr.Status(key)
		items, err := skills.ListAll(st.Workspace)
		if err != nil {
			b.sendText(key.ChatID, "❌ "+err.Error())
			return
		}
		if len(items) == 0 {
			b.sendText(key.ChatID, "No skills found in ~/.gemini/config/skills or workspace .gemini/skills.")
			return
		}
		var sb strings.Builder
		sb.WriteString("📚 Installed Skills:\n")
		for _, s := range items {
			sb.WriteString(fmt.Sprintf("\n• %s [%s]", s.Name, s.Scope))
			if s.Description != "" {
				sb.WriteString(" — " + s.Description)
			}
		}
		b.sendText(key.ChatID, sb.String())
	case "learn":
		prompt := buildLearnPrompt(args)
		b.startStream(key)
		if err := b.mgr.SendPrompt(ctx, key, prompt, nil); err != nil {
			b.sendText(key.ChatID, "⚠️ "+err.Error())
		}
	case "upload":
		b.mu.Lock()
		tokens := b.uploadTokens
		b.mu.Unlock()
		if !b.cfg.Upload.Enabled || tokens == nil {
			b.sendText(key.ChatID, "Upload server is not enabled in config.yaml.")
			return
		}
		tok, err := tokens.IssueEphemeralToken()
		if err != nil {
			b.sendText(key.ChatID, "❌ "+err.Error())
			return
		}
		b.sendText(key.ChatID, b.FormatUploadLinkMessage(tok))
	}
}

func buildLearnPrompt(topic string) string {
	base := "Review our recent conversation, corrections, and working solution. Persist the reusable workflow or fix as a skill in ~/.gemini/config/skills/<skill-name>/SKILL.md (with YAML frontmatter name & description, verified steps, and pitfalls to avoid), or update the workspace GEMINI.md if it is project-specific. Summarize what you saved."
	if strings.TrimSpace(topic) == "" {
		return base
	}
	return fmt.Sprintf("Focus on topic %q. %s", strings.TrimSpace(topic), base)
}

func (b *Bot) handleCallback(ctx context.Context, cq *tgbotapi.CallbackQuery) {
	_, _ = b.api.Request(tgbotapi.NewCallback(cq.ID, ""))
	if cq.Message == nil {
		return
	}
	key := session.SessionKey{ChatID: cq.Message.Chat.ID}
	data := cq.Data

	switch {
	case strings.HasPrefix(data, "ws:"):
		name := strings.TrimPrefix(data, "ws:")
		ws, ok := b.cfg.FindWorkspace(name)
		if !ok {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ Workspace not found.")
			return
		}
		if err := b.mgr.SwitchWorkspace(key, ws.Path); err != nil {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ "+err.Error())
			return
		}
		b.editText(key.ChatID, cq.Message.MessageID, fmt.Sprintf("📁 Workspace: %s (%s)", ws.Name, ws.Path))
	case strings.HasPrefix(data, "resume:"):
		sid := strings.TrimPrefix(data, "resume:")
		if err := b.mgr.ResumeConversation(ctx, key, sid); err != nil {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ "+err.Error())
			return
		}
		b.editText(key.ChatID, cq.Message.MessageID, "▶️ Resumed session: "+sid)
	case strings.HasPrefix(data, "mode:"):
		mode := strings.TrimPrefix(data, "mode:")
		if err := b.mgr.SetMode(ctx, key, mode); err != nil {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ "+err.Error())
			return
		}
		b.editText(key.ChatID, cq.Message.MessageID, "⚙️ Mode set to: "+mode)
	case strings.HasPrefix(data, "model:"):
		mdl := strings.TrimPrefix(data, "model:")
		if err := b.mgr.SetModel(ctx, key, mdl); err != nil {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ "+err.Error())
			return
		}
		b.editText(key.ChatID, cq.Message.MessageID, "🧠 Model set to: "+mdl)
	case strings.HasPrefix(data, "perm:"):
		parts := strings.SplitN(strings.TrimPrefix(data, "perm:"), ":", 2)
		if len(parts) != 2 {
			return
		}
		reqID, optID := parts[0], parts[1]
		cancelled := optID == "__cancel__"
		if ok := b.mgr.ResolvePermission(reqID, optID, cancelled); !ok {
			b.editText(key.ChatID, cq.Message.MessageID, "⌛ Permission request expired.")
			return
		}
		if cancelled {
			b.editText(key.ChatID, cq.Message.MessageID, "❌ Rejected by user")
		} else {
			b.editText(key.ChatID, cq.Message.MessageID, "✅ Approved ("+optID+")")
		}
	}
}

func (b *Bot) startStream(key session.SessionKey) {
	sent, err := b.api.Send(tgbotapi.NewMessage(key.ChatID, "⏳ Processing..."))
	if err != nil {
		return
	}
	sv := &streamView{
		msgIDs:   []int{sent.MessageID},
		lastSent: []string{""},
	}
	sv.debouncer = NewDebouncer(1200*time.Millisecond, func(fullText string) {
		b.flushStream(key, sv, fullText)
	})
	b.mu.Lock()
	b.streams[key] = sv
	b.mu.Unlock()
}

func (b *Bot) flushStream(key session.SessionKey, sv *streamView, fullText string) {
	if strings.TrimSpace(fullText) == "" {
		return
	}
	chunks := SplitMessage(fullText, MaxMarkdownChunkLen)
	for i, chunk := range chunks {
		if i < len(sv.msgIDs) {
			if sv.lastSent[i] == chunk {
				continue
			}
			b.editSingleHTML(key.ChatID, sv.msgIDs[i], chunk)
			sv.lastSent[i] = chunk
		} else {
			sent, err := b.sendSingleHTML(key.ChatID, chunk)
			if err == nil {
				sv.msgIDs = append(sv.msgIDs, sent.MessageID)
				sv.lastSent = append(sv.lastSent, chunk)
			}
		}
	}
}

func (b *Bot) OnChunk(key session.SessionKey, text string) {
	b.mu.Lock()
	sv := b.streams[key]
	b.mu.Unlock()
	if sv != nil {
		sv.debouncer.Push(text)
	}
}

func (b *Bot) OnDone(key session.SessionKey, err error) {
	b.mu.Lock()
	sv := b.streams[key]
	delete(b.streams, key)
	b.mu.Unlock()
	if sv != nil {
		sv.debouncer.FlushNow()
	}
	if err != nil {
		b.sendText(key.ChatID, "❌ Turn ended with error: "+err.Error())
	}
}

func (b *Bot) OnPermission(key session.SessionKey, reqID string, req acp.PermissionRequest) {
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, opt := range req.Options {
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData(opt.Name, "perm:"+reqID+":"+opt.OptionID),
		))
	}
	if len(rows) == 0 {
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("Reject", "perm:"+reqID+":__cancel__"),
		))
	}
	body := fmt.Sprintf("🔐 Permission Required\n%s", req.Title)
	if req.Command != "" {
		body += "\n\n" + req.Command
	}
	m := tgbotapi.NewMessage(key.ChatID, body)
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, _ = b.api.Send(m)
}

func (b *Bot) downloadFile(fileID, name string) (string, error) {
	url, err := b.api.GetFileDirectURL(fileID)
	if err != nil {
		return "", err
	}
	resp, err := http.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if err := os.MkdirAll(b.cfg.TempDir, 0o755); err != nil {
		return "", err
	}
	if name == "" {
		name = "attachment"
	}
	dstPath := filepath.Join(b.cfg.TempDir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(name)))
	f, err := os.Create(dstPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(f, resp.Body); err != nil {
		return "", err
	}
	return dstPath, nil
}

func (b *Bot) SetUploadTokens(tokens *upload.TokenStore) {
	b.mu.Lock()
	b.uploadTokens = tokens
	b.mu.Unlock()
}

func (b *Bot) SetUploadPublicURL(url string) {
	b.mu.Lock()
	b.uploadPublicURL = strings.TrimRight(strings.TrimSpace(url), "/")
	b.mu.Unlock()
}

func (b *Bot) FormatUploadLinkMessage(token string) string {
	pub := strings.TrimRight(strings.TrimSpace(b.cfg.Upload.PublicURL), "/")
	if pub == "" {
		b.mu.Lock()
		pub = b.uploadPublicURL
		b.mu.Unlock()
	}
	if pub != "" {
		return fmt.Sprintf("📤 Upload link (expires in %s):\n%s/?t=%s", b.cfg.Upload.TokenTTL, pub, token)
	}
	if b.cfg.Upload.Cloudflared {
		return fmt.Sprintf("📤 Upload link (expires in %s):\nhttp://%s/?t=%s\n\nNote: cloudflared tunnel is still starting or failed to start (check service logs).", b.cfg.Upload.TokenTTL, b.cfg.Upload.ListenAddr, token)
	}
	return fmt.Sprintf("📤 Upload link (expires in %s):\nhttp://%s/?t=%s\n\nNote: public_url is not configured; accessible via tunnel or SSH forward.", b.cfg.Upload.TokenTTL, b.cfg.Upload.ListenAddr, token)
}

func FormatUploadCompleteMessage(file upload.CompletedFile) string {
	return fmt.Sprintf("✅ Upload complete: %s (%s)\nSaved to: `%s`", file.Filename, formatByteSize(file.Size), file.Path)
}

func formatByteSize(bytes int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case bytes < kb:
		return fmt.Sprintf("%d B", bytes)
	case bytes < mb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/kb)
	case bytes < gb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/mb)
	default:
		return fmt.Sprintf("%.2f GB", float64(bytes)/gb)
	}
}

func (b *Bot) NotifyUploadComplete(ctx context.Context, file upload.CompletedFile) {
	if b == nil || b.api == nil {
		return
	}
	b.sendText(b.cfg.AllowedUserID, FormatUploadCompleteMessage(file))
}

func (b *Bot) sendText(chatID int64, text string) {
	if text == "" || b.api == nil {
		return
	}
	for _, chunk := range SplitMessage(text, MaxMarkdownChunkLen) {
		_, _ = b.sendSingleHTML(chatID, chunk)
	}
}

func (b *Bot) editText(chatID int64, msgID int, text string) {
	if text == "" || b.api == nil {
		return
	}
	chunks := SplitMessage(text, MaxMarkdownChunkLen)
	b.editSingleHTML(chatID, msgID, chunks[0])
	for _, chunk := range chunks[1:] {
		_, _ = b.sendSingleHTML(chatID, chunk)
	}
}

func (b *Bot) sendSingleHTML(chatID int64, raw string) (tgbotapi.Message, error) {
	formatted := FormatTelegramHTML(raw)
	if len(formatted) <= MaxTelegramMessageLen {
		msg := tgbotapi.NewMessage(chatID, formatted)
		msg.ParseMode = tgbotapi.ModeHTML
		msg.DisableWebPagePreview = true
		if sent, err := b.api.Send(msg); err == nil {
			return sent, nil
		}
	}
	plain := raw
	if len(plain) > MaxTelegramMessageLen {
		plain = plain[:MaxTelegramMessageLen]
	}
	return b.api.Send(tgbotapi.NewMessage(chatID, plain))
}

func (b *Bot) editSingleHTML(chatID int64, msgID int, raw string) {
	formatted := FormatTelegramHTML(raw)
	if len(formatted) <= MaxTelegramMessageLen {
		edit := tgbotapi.NewEditMessageText(chatID, msgID, formatted)
		edit.ParseMode = tgbotapi.ModeHTML
		edit.DisableWebPagePreview = true
		if _, err := b.api.Send(edit); err == nil {
			return
		}
	}
	plain := raw
	if len(plain) > MaxTelegramMessageLen {
		plain = plain[:MaxTelegramMessageLen]
	}
	_, _ = b.api.Send(tgbotapi.NewEditMessageText(chatID, msgID, plain))
}

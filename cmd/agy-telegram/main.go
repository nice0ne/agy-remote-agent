package main

import (
	"context"
	"flag"
	"log"
	"os/signal"
	"syscall"

	"github.com/msam/agy-remote-agent/internal/acp"
	"github.com/msam/agy-remote-agent/internal/config"
	"github.com/msam/agy-remote-agent/internal/history"
	"github.com/msam/agy-remote-agent/internal/telegram"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "Path to YAML configuration file")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lister := &history.CLILister{AgyPath: cfg.AgyPath}
	bot, err := telegram.NewBot(cfg, lister, func(c context.Context, cwd string) (acp.Client, error) {
		return acp.StartProcess(c, cfg.AgyPath, cwd)
	})
	if err != nil {
		log.Fatalf("create bot: %v", err)
	}

	log.Printf("agy-telegram started (allowed_user_id=%d, agy=%s)", cfg.AllowedUserID, cfg.AgyPath)
	if err := bot.Run(ctx); err != nil {
		log.Fatalf("bot exited: %v", err)
	}
	log.Println("agy-telegram stopped cleanly")
}

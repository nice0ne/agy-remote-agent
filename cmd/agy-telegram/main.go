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
	"github.com/msam/agy-remote-agent/internal/upload"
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

	if cfg.Upload.Enabled {
		tokens := upload.NewTokenStore(cfg.Upload.AuthToken, cfg.Upload.TokenTTL)
		bot.SetUploadTokens(tokens)
		uploadSrv, err := upload.NewServer(cfg.Upload, tokens, bot.NotifyUploadComplete)
		if err != nil {
			log.Fatalf("create upload server: %v", err)
		}
		uploadSrv.SetUIHandler(upload.UIHandler())
		log.Printf("upload server listening on %s (dir=%s)", cfg.Upload.ListenAddr, cfg.Upload.Dir)
		go func() {
			if err := uploadSrv.Run(ctx); err != nil {
				log.Printf("upload server exited: %v", err)
			}
		}()
		if cfg.Upload.Cloudflared && cfg.Upload.PublicURL == "" {
			go func() {
				err := upload.StartCloudflared(ctx, cfg.Upload.CloudflaredPath, cfg.Upload.ListenAddr, func(u string) {
					bot.SetUploadPublicURL(u)
					log.Printf("cloudflared quick tunnel ready: %s", u)
				})
				if err != nil {
					log.Printf("cloudflared exited: %v", err)
				}
			}()
		}
	}

	log.Printf("agy-telegram started (allowed_user_id=%d, agy=%s)", cfg.AllowedUserID, cfg.AgyPath)
	if err := bot.Run(ctx); err != nil {
		log.Fatalf("bot exited: %v", err)
	}
	log.Println("agy-telegram stopped cleanly")
}

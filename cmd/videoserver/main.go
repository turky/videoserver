// Command videoserver records TV from PT3 tuners and serves an EPG web UI.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/epgdump"
	"videoserver/internal/recpt1"
)

const usage = `usage: videoserver [-config config.toml] [-v] <command> [args]

設定は -config のファイルを読んだあと、次のうち最初に見つかったファイルで上書きする:
  $VIDEOSERVER_CONF, ~/.config/videoserver/videoserver_conf.toml, /etc/videoserver/videoserver_conf.toml

commands:
  scan [-type all|GR|BS] [-all] [-o file]     受信可能なチャンネルを探してDBに登録する
  channels                                    登録済みチャンネルの一覧
  channels import <file>                      scan -o で書き出したJSONを取り込む
  channels enable|disable <id>...             番組表・EPG取得の対象にする/外す
  epg [-type all|GR|BS] [-local]              番組表を取得する（serve 動作中はそちらに依頼）
  programs [-at "2006-01-02 15:04"] [-type GR] 指定時刻に放送中の番組
  reserve [list [-all]]                       予約の一覧
  reserve add -sid N (-eid N | -at "...")     番組を予約する
  reserve cancel <id>...                      予約の取り消し・録画中なら停止
  recordings                                  録画の一覧
  serve                                       常駐: 予約録画・毎日の番組表取得・Web API
`

// app bundles what the subcommands need.
type app struct {
	cfg config.Config
	log *slog.Logger
}

func (a *app) openDB(ctx context.Context) (*db.DB, error) {
	return db.Open(ctx, a.cfg.DBPath())
}

func (a *app) recpt1() recpt1.Runner {
	return recpt1.Runner{Path: a.cfg.Recpt1.Path, Logger: a.log}
}

func (a *app) epgdump() epgdump.Runner {
	return epgdump.Runner{Path: a.cfg.Epgdump.Path}
}

func main() {
	fs := flag.NewFlagSet("videoserver", flag.ExitOnError)
	cfgPath := fs.String("config", "config.toml", "設定ファイル")
	verbose := fs.Bool("v", false, "デバッグログを出す")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	fs.Parse(os.Args[1:])

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	if fs.NArg() == 0 {
		fs.Usage()
		os.Exit(2)
	}
	var overlays []string
	local, err := config.LocalPath()
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}
	if local != "" {
		overlays = append(overlays, local)
	}
	cfg, err := config.Load(*cfgPath, overlays...)
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}
	log.Debug("config", "files", cfg.Sources)
	a := &app{cfg: cfg, log: log}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd, args := fs.Arg(0), fs.Args()[1:]
	switch cmd {
	case "scan":
		err = a.runScan(ctx, args)
	case "channels":
		err = a.runChannels(ctx, args)
	case "epg":
		err = a.runEPG(ctx, args)
	case "programs":
		err = a.runPrograms(ctx, args)
	case "reserve":
		err = a.runReserve(ctx, args)
	case "recordings":
		err = a.runRecordings(ctx, args)
	case "serve":
		err = a.runServe(ctx, args)
	default:
		fs.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Error(cmd+" failed", "err", err)
		os.Exit(1)
	}
}

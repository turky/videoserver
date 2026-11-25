// Command videoserver records TV from PT3 tuners and serves an EPG web UI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"videoserver/internal/config"
	"videoserver/internal/epgdump"
	"videoserver/internal/model"
	"videoserver/internal/recpt1"
	"videoserver/internal/scan"
)

const usage = `usage: videoserver [-config config.toml] [-v] <command> [args]

commands:
  scan [-type all|GR|BS] [-all] [-o file]   受信可能なチャンネルを探して保存する
`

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
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd, args := fs.Arg(0), fs.Args()[1:]
	switch cmd {
	case "scan":
		err = runScan(ctx, cfg, log, args)
	default:
		fs.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Error(cmd+" failed", "err", err)
		os.Exit(1)
	}
}

func runScan(ctx context.Context, cfg config.Config, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	typ := fs.String("type", "all", "all | GR | BS")
	all := fs.Bool("all", false, "ワンセグ・データ・ラジオも含める")
	out := fs.String("o", filepath.Join(cfg.Paths.DataDir, "channels.json"), "出力先")
	fs.Parse(args)

	s := &scan.Scanner{
		Cfg:        cfg,
		Recpt1:     recpt1.Runner{Path: cfg.Recpt1.Path, Logger: log},
		Epgdump:    epgdump.Runner{Path: cfg.Epgdump.Path},
		Log:        log,
		IncludeAll: *all,
	}

	var (
		chs  []model.Channel
		errs []error
	)
	if *typ == "all" || *typ == "GR" {
		log.Info("scanning GR", "from", cfg.Scan.GRChannelFrom, "to", cfg.Scan.GRChannelTo)
		got, err := s.ScanGR(ctx)
		chs = append(chs, got...)
		errs = append(errs, err)
	}
	if *typ == "all" || *typ == "BS" {
		log.Info("scanning BS", "channels", cfg.Scan.BSChannels)
		got, err := s.ScanBS(ctx)
		chs = append(chs, got...)
		errs = append(errs, err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// 一部の種別だけスキャンした場合は、既存ファイルの他の種別を残す
	if *typ != "all" {
		if b, err := os.ReadFile(*out); err == nil {
			var prev []model.Channel
			if err := json.Unmarshal(b, &prev); err != nil {
				return fmt.Errorf("read existing %s: %w", *out, err)
			}
			for _, c := range prev {
				if string(c.Type) != *typ {
					chs = append(chs, c)
				}
			}
		}
	}
	scan.SortChannels(chs)

	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(chs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	for _, c := range chs {
		fmt.Printf("%-3s %-8s sid=%-6d %s\n", c.Type, c.Channel, c.ServiceID, c.Name)
	}
	log.Info("scan done", "services", len(chs), "output", *out)
	return errors.Join(errs...)
}

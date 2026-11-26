package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"videoserver/internal/config"
	"videoserver/internal/model"
	"videoserver/internal/scan"
)

func (a *app) runScan(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	typ := fs.String("type", "all", "all | GR | BS")
	all := fs.Bool("all", false, "ワンセグ・データ・ラジオも含める")
	out := fs.String("o", "", "結果をJSONにも書き出す")
	fs.Parse(args)

	s := &scan.Scanner{Cfg: a.cfg, Recpt1: a.recpt1(), Epgdump: a.epgdump(), Log: a.log, IncludeAll: *all}
	var (
		chs  []model.Channel
		errs []error
	)
	if *typ == "all" || *typ == "GR" {
		a.log.Info("scanning GR", "from", a.cfg.Scan.GRChannelFrom, "to", a.cfg.Scan.GRChannelTo)
		got, err := s.ScanGR(ctx)
		chs = append(chs, got...)
		errs = append(errs, err)
	}
	if *typ == "all" || *typ == "BS" {
		a.log.Info("scanning BS", "channels", a.cfg.Scan.BSChannels)
		got, err := s.ScanBS(ctx)
		chs = append(chs, got...)
		errs = append(errs, err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	scan.SortChannels(chs)

	d, err := a.openDB(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	added, err := d.UpsertChannels(ctx, chs)
	if err != nil {
		return err
	}
	if *out != "" {
		if err := writeJSON(*out, chs); err != nil {
			return err
		}
	}
	for _, c := range chs {
		fmt.Printf("%-3s %-8s sid=%-6d %s\n", c.Type, c.Channel, c.ServiceID, c.Name)
	}
	a.log.Info("scan done", "services", len(chs), "new", len(added), "db", a.cfg.DBPath())
	return errors.Join(errs...)
}

func (a *app) runChannels(ctx context.Context, args []string) error {
	d, err := a.openDB(ctx)
	if err != nil {
		return err
	}
	defer d.Close()

	if len(args) == 0 {
		chs, err := d.ListChannels(ctx, "", false)
		if err != nil {
			return err
		}
		for _, c := range chs {
			mark := " "
			if !c.Enabled {
				mark = "x"
			}
			fmt.Printf("%4d %s %-3s %-8s sid=%-6d %s\n", c.ID, mark, c.Type, c.Channel, c.ServiceID, c.Name)
		}
		fmt.Printf("(%d channels, x = disabled)\n", len(chs))
		return nil
	}

	switch args[0] {
	case "import":
		if len(args) != 2 {
			return errors.New("usage: channels import <file>")
		}
		b, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		var chs []model.Channel
		if err := json.Unmarshal(b, &chs); err != nil {
			return err
		}
		for _, c := range chs {
			if !c.Type.Valid() || c.Channel == "" {
				return fmt.Errorf("invalid channel entry: %+v", c)
			}
		}
		added, err := d.UpsertChannels(ctx, chs)
		if err != nil {
			return err
		}
		a.log.Info("imported", "entries", len(chs), "new", len(added))
	case "enable", "disable":
		if len(args) < 2 {
			return fmt.Errorf("usage: channels %s <id>...", args[0])
		}
		for _, s := range args[1:] {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return fmt.Errorf("bad id %q", s)
			}
			if err := d.SetChannelEnabled(ctx, id, args[0] == "enable"); err != nil {
				return fmt.Errorf("channel %d: %w", id, err)
			}
		}
	default:
		return fmt.Errorf("unknown channels subcommand %q", args[0])
	}
	return nil
}

func parseType(s string) ([]config.BroadcastType, error) {
	if s == "all" || s == "" {
		return nil, nil
	}
	bt := config.BroadcastType(s)
	if !bt.Valid() {
		return nil, fmt.Errorf("unknown type %q", s)
	}
	return []config.BroadcastType{bt}, nil
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

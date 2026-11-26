package main

import (
	"context"
	"flag"
	"fmt"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/epg"
	"videoserver/internal/model"
	"videoserver/internal/tuner"
)

func (a *app) runEPG(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("epg", flag.ExitOnError)
	typ := fs.String("type", "all", "all | GR | BS")
	fs.Parse(args)
	types, err := parseType(*typ)
	if err != nil {
		return err
	}

	d, err := a.openDB(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	c := &epg.Collector{
		Cfg: a.cfg, DB: d, Tuners: tuner.NewManager(a.cfg.Tuners),
		Recpt1: a.recpt1(), Epgdump: a.epgdump(), Log: a.log,
	}
	res, err := c.Run(ctx, types...)
	a.log.Info("epg done", "result", res.String(), "failed", res.Failed)
	if err != nil {
		return err
	}
	// 番組の時間変更を予約に反映する（serve が動いていれば次のポーリングで録画中のものにも効く）
	changed, err := d.SyncReservationTimes(ctx)
	if err != nil {
		return err
	}
	for _, r := range changed {
		a.log.Info("reservation time changed", "id", r.ID, "title", r.Title, "start", r.Start.Format("01/02 15:04"), "end", r.End.Format("15:04"))
	}

	// 局ごとに何日先まで番組表が取れたか
	cov, err := d.ProgramCoverage(ctx)
	if err != nil {
		return err
	}
	chs, err := d.ListChannels(ctx, "", true)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, ch := range chs {
		if types != nil && ch.Type != types[0] {
			continue
		}
		end, ok := cov[ch.Key()]
		if !ok {
			fmt.Printf("%-3s sid=%-6d %-20s 番組なし\n", ch.Type, ch.ServiceID, ch.Name)
			continue
		}
		fmt.Printf("%-3s sid=%-6d %-20s %s まで (%.1f日分)\n", ch.Type, ch.ServiceID, ch.Name,
			end.Format("01/02 15:04"), end.Sub(now).Hours()/24)
	}
	return nil
}

func (a *app) runPrograms(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("programs", flag.ExitOnError)
	at := fs.String("at", "", `時刻 "2006-01-02 15:04"（省略時は現在）`)
	typ := fs.String("type", "all", "all | GR | BS")
	fs.Parse(args)

	t := time.Now()
	if *at != "" {
		var err error
		if t, err = time.ParseInLocation("2006-01-02 15:04", *at, time.Local); err != nil {
			return err
		}
	}
	types, err := parseType(*typ)
	if err != nil {
		return err
	}
	var bt config.BroadcastType
	if types != nil {
		bt = types[0]
	}

	d, err := a.openDB(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	chs, err := d.ListChannels(ctx, bt, true)
	if err != nil {
		return err
	}
	keys := make([]model.ServiceKey, len(chs))
	for i, c := range chs {
		keys[i] = c.Key()
	}
	ps, err := d.ListPrograms(ctx, db.ProgramFilter{From: t, To: t.Add(time.Second), Services: keys})
	if err != nil {
		return err
	}
	byKey := map[model.ServiceKey]model.Program{}
	for _, p := range ps {
		byKey[model.ServiceKey{NetworkID: p.NetworkID, ServiceID: p.ServiceID}] = p
	}
	for _, c := range chs {
		p, ok := byKey[c.Key()]
		if !ok {
			fmt.Printf("%-3s %-20s -\n", c.Type, c.Name)
			continue
		}
		fmt.Printf("%-3s %-20s %s-%s %s\n", c.Type, c.Name, p.Start.Format("15:04"), p.End.Format("15:04"), p.Title)
	}
	return nil
}

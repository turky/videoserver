package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"time"

	"videoserver/internal/db"
	"videoserver/internal/model"
	"videoserver/internal/recorder"
	"videoserver/internal/tuner"
)

func (a *app) newRecorder(d *db.DB, tuners *tuner.Manager) *recorder.Service {
	return &recorder.Service{
		DB: d, Tuners: tuners, Recpt1: a.recpt1(), Log: a.log,
		Dir:        a.cfg.Paths.RecordingDir,
		PreMargin:  time.Duration(a.cfg.Record.PreMarginSeconds) * time.Second,
		PostMargin: time.Duration(a.cfg.Record.PostMarginSeconds) * time.Second,
	}
}

func (a *app) runReserve(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	d, err := a.openDB(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	svc := a.newRecorder(d, tuner.NewManager(a.cfg.Tuners))

	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("reserve add", flag.ExitOnError)
		sid := fs.Int("sid", 0, "service id（必須）")
		nid := fs.Int("nid", 0, "network id（sidが重複する場合のみ）")
		eid := fs.Int("eid", 0, "event id")
		at := fs.String("at", "", `この時刻に放送中の番組 "2006-01-02 15:04"`)
		fs.Parse(args[1:])
		key, err := a.findProgram(ctx, d, *nid, *sid, *eid, *at)
		if err != nil {
			return err
		}
		r, conflicts, err := svc.Reserve(ctx, key)
		if err != nil {
			return err
		}
		printReservation(r)
		for _, c := range conflicts {
			fmt.Print("  ! チューナー不足（競合）: ")
			printReservation(c)
		}
	case "list":
		fs := flag.NewFlagSet("reserve list", flag.ExitOnError)
		all := fs.Bool("all", false, "終了・取消済みも表示")
		fs.Parse(args[1:])
		f := db.ReservationFilter{Statuses: []model.ReservationStatus{model.StatusScheduled, model.StatusRecording}}
		if *all {
			f = db.ReservationFilter{}
		}
		rs, err := d.ListReservations(ctx, f)
		if err != nil {
			return err
		}
		for _, r := range rs {
			printReservation(r)
		}
		fmt.Printf("(%d reservations)\n", len(rs))
	case "cancel":
		if len(args) < 2 {
			return errors.New("usage: reserve cancel <id>...")
		}
		for _, s := range args[1:] {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return fmt.Errorf("bad id %q", s)
			}
			if err := svc.Cancel(ctx, id); err != nil {
				return fmt.Errorf("reservation %d: %w", id, err)
			}
			fmt.Printf("cancelled %d\n", id)
		}
	default:
		return fmt.Errorf("unknown reserve subcommand %q", args[0])
	}
	return nil
}

// findProgram resolves CLI flags to a program key.
func (a *app) findProgram(ctx context.Context, d *db.DB, nid, sid, eid int, at string) (model.ProgramKey, error) {
	if sid == 0 {
		return model.ProgramKey{}, errors.New("-sid is required")
	}
	if nid == 0 {
		chs, err := d.ListChannels(ctx, "", false)
		if err != nil {
			return model.ProgramKey{}, err
		}
		for _, c := range chs {
			if c.ServiceID == sid {
				if nid != 0 {
					return model.ProgramKey{}, fmt.Errorf("sid %d is ambiguous; give -nid", sid)
				}
				nid = c.NetworkID
			}
		}
		if nid == 0 {
			return model.ProgramKey{}, fmt.Errorf("no channel with sid %d", sid)
		}
	}
	if eid != 0 {
		return model.ProgramKey{NetworkID: nid, ServiceID: sid, EventID: eid}, nil
	}
	if at == "" {
		return model.ProgramKey{}, errors.New("give -eid or -at")
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", at, time.Local)
	if err != nil {
		return model.ProgramKey{}, err
	}
	ps, err := d.ListPrograms(ctx, db.ProgramFilter{From: t, To: t.Add(time.Second), Services: []model.ServiceKey{{NetworkID: nid, ServiceID: sid}}})
	if err != nil {
		return model.ProgramKey{}, err
	}
	if len(ps) == 0 {
		return model.ProgramKey{}, fmt.Errorf("no program on sid %d at %s", sid, at)
	}
	return ps[0].ProgramKey, nil
}

func printReservation(r model.Reservation) {
	fmt.Printf("%4d %-9s %s %s-%s %-3s sid=%-5d %s", r.ID, r.Status, r.Start.Format("01/02(Mon)"),
		r.Start.Format("15:04"), r.End.Format("15:04"), r.Type, r.ServiceID, r.Title)
	if r.Note != "" {
		fmt.Printf("  [%s]", r.Note)
	}
	fmt.Println()
}

func (a *app) runRecordings(ctx context.Context, args []string) error {
	d, err := a.openDB(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	recs, err := d.ListRecordings(ctx, 50)
	if err != nil {
		return err
	}
	for _, r := range recs {
		fmt.Printf("%4d %-9s %s %8.1fMB %s", r.ID, r.Status, r.StartedAt.Format("01/02 15:04"), float64(r.Size)/1e6, r.Path)
		if r.Error != "" {
			fmt.Printf("  [%s]", r.Error)
		}
		fmt.Println()
	}
	return nil
}

// runServe runs the recording scheduler until SIGINT/SIGTERM.
// (手順4で HTTP サーバーと毎日の EPG 取得をここに足す)
func (a *app) runServe(ctx context.Context, args []string) error {
	d, err := a.openDB(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	svc := a.newRecorder(d, tuner.NewManager(a.cfg.Tuners))
	a.log.Info("serve started", "recording_dir", a.cfg.Paths.RecordingDir)
	return svc.Run(ctx)
}

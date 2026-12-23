package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"videoserver/internal/api"
	"videoserver/internal/encoder"
	"videoserver/internal/epg"
	"videoserver/internal/recorder"
	"videoserver/internal/tuner"
	"videoserver/web"
)

// runServe runs the recorder, the daily EPG job and the HTTP API until
// SIGINT/SIGTERM. All of them share one tuner manager, so recordings
// preempt EPG captures.
func (a *app) runServe(ctx context.Context, args []string) error {
	d, err := a.openDB(ctx)
	if err != nil {
		return err
	}
	defer d.Close()

	tuners := tuner.NewManager(a.cfg.Tuners)
	rec := a.newRecorder(d, tuners)
	daily := &epg.Daily{
		Collector: &epg.Collector{
			Cfg: a.cfg, DB: d, Tuners: tuners, Recpt1: a.recpt1(), Epgdump: a.epgdump(), Log: a.log,
		},
		DB: d, DailyAt: a.cfg.EPG.DailyAt, Log: a.log,
		OnDone: func(ctx context.Context, _ epg.Result, _ error) {
			// 番組の時間変更を予約と録画中の終了時刻に反映する
			changed, err := d.SyncReservationTimes(ctx)
			if err != nil {
				a.log.Error("sync reservation times", "err", err)
				return
			}
			rec.ApplyTimeChanges(changed)
			// 新しく番組表に載った番組をキーワード録画で予約する
			applyRules(ctx, a, rec)
		},
	}
	static := web.Handler()
	if static == nil {
		a.log.Warn("web UI is not built; run `make web` (API only)")
	}
	enc := &encoder.Service{
		DB: d, FFmpeg: a.cfg.Encode.FFmpegPath, Concurrency: a.cfg.Encode.Concurrency,
		InputArgs: a.cfg.Encode.InputArgs, OutputArgs: a.cfg.Encode.OutputArgs, Dir: a.cfg.Paths.EncodeDir, Log: a.log,
	}
	apiServer := &api.Server{DB: d, Rec: rec, Tuners: tuners, EPG: daily, Enc: enc, Log: a.log, Static: static,
		BasePath: a.cfg.Server.Base(), Links: a.cfg.UI.Links}

	ln, err := net.Listen("tcp", a.cfg.Server.Listen)
	if err != nil {
		return err
	}
	httpServer := &http.Server{
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	if u, err := rec.Disk(); err != nil {
		a.log.Warn("disk check", "err", err)
	} else {
		lvl := slog.LevelInfo
		if u.Free < a.cfg.Record.MinFreeBytes() {
			lvl = slog.LevelWarn
		}
		a.log.Log(ctx, lvl, "recording disk", "free_gb", fmt.Sprintf("%.1f", float64(u.Free)/1e9),
			"total_gb", fmt.Sprintf("%.1f", float64(u.Total)/1e9), "min_free_gb", a.cfg.Record.MinFreeGB)
	}
	a.log.Info("config", "files", strings.Join(a.cfg.Sources, ", "))
	a.log.Info("serve started", "listen", ln.Addr().String(), "url", a.cfg.Server.LocalURL(),
		"recording_dir", a.cfg.Paths.RecordingDir, "epg_daily_at", a.cfg.EPG.DailyAt)

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	fail := func(err error) {
		if err != nil {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	// 前回の起動から後に足された番組（epg -local）や、止まっている間の時間の経過を反映する
	applyRules(runCtx, a, rec)
	wg.Go(func() { fail(rec.Run(runCtx)); stop() })
	wg.Go(func() { fail(daily.Run(runCtx)); stop() })
	wg.Go(func() { fail(enc.Run(runCtx)); stop() })
	wg.Go(func() {
		if err := httpServer.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			fail(err)
			stop()
		}
	})
	<-runCtx.Done()
	a.log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	fail(httpServer.Shutdown(shutdownCtx))
	wg.Wait()
	return errors.Join(errs...)
}

func applyRules(ctx context.Context, a *app, rec *recorder.Service) {
	res, err := rec.ApplyRules(ctx)
	if err != nil {
		if ctx.Err() == nil {
			a.log.Error("keyword rules", "err", err)
		}
		return
	}
	a.log.Info("keyword rules applied", "added", res.Added, "removed", res.Removed)
}

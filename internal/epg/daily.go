package epg

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"videoserver/internal/db"
)

// Daily runs the collector once a day at DailyAt ("HH:MM", local time),
// on startup when the last successful run is too old, and on Trigger.
type Daily struct {
	Collector *Collector
	DB        *db.DB
	DailyAt   string
	Log       *slog.Logger
	// StartupDelay postpones the catch-up run after start (default 1 min),
	// so a restart does not immediately grab tuners.
	StartupDelay time.Duration
	// OnDone is called after every run (e.g. to sync reservation times).
	OnDone func(ctx context.Context, res Result, err error)

	mu      sync.Mutex
	running bool
	trigger chan struct{}
	once    sync.Once
}

func (d *Daily) init() {
	d.once.Do(func() { d.trigger = make(chan struct{}, 1) })
}

// Trigger requests an immediate run. It returns false when a run is in progress.
func (d *Daily) Trigger() bool {
	d.init()
	d.mu.Lock()
	running := d.running
	d.mu.Unlock()
	if running {
		return false
	}
	select {
	case d.trigger <- struct{}{}:
	default:
	}
	return true
}

func (d *Daily) Running() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.running
}

// NextRun returns the next daily run time after now.
func NextRun(now time.Time, hhmm string) (time.Time, error) {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return time.Time{}, fmt.Errorf("daily_at %q: %w", hhmm, err)
	}
	next := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next, nil
}

func (d *Daily) Run(ctx context.Context) error {
	d.init()
	if _, err := NextRun(time.Now(), d.DailyAt); err != nil {
		return err
	}

	// 前回の成功から24時間以上経っていれば、起動後に一度取得する
	catchUp := false
	if job, ok, err := d.DB.LastEpgJob(ctx); err != nil {
		return err
	} else if !ok || (job.Status != "done" && job.Status != "partial") || time.Since(job.StartedAt) > 24*time.Hour {
		catchUp = true
	}
	delay := d.StartupDelay
	if delay == 0 {
		delay = time.Minute
	}

	for {
		next, _ := NextRun(time.Now(), d.DailyAt)
		wait := time.Until(next)
		if catchUp {
			wait = delay
			catchUp = false
			d.Log.Info("epg catch-up run scheduled", "in", delay)
		} else {
			d.Log.Info("next epg run", "at", next.Format("01/02 15:04"))
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		case <-d.trigger:
			timer.Stop()
			d.Log.Info("epg run triggered")
		}
		d.runOnce(ctx)
	}
}

func (d *Daily) runOnce(ctx context.Context) {
	d.mu.Lock()
	d.running = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.running = false
		d.mu.Unlock()
	}()
	res, err := d.Collector.Run(ctx)
	if err != nil {
		d.Log.Warn("epg run finished with errors", "result", res.String(), "err", err)
	} else {
		d.Log.Info("epg run done", "result", res.String())
	}
	if d.OnDone != nil && ctx.Err() == nil {
		d.OnDone(ctx, res, err)
	}
}

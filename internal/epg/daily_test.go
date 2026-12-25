package epg

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/model"
)

func TestNextRun(t *testing.T) {
	loc := time.FixedZone("JST", 9*3600)
	for _, tt := range []struct {
		now  time.Time
		want time.Time
	}{
		{time.Date(2026, 11, 26, 3, 0, 0, 0, loc), time.Date(2026, 11, 26, 4, 0, 0, 0, loc)},
		{time.Date(2026, 11, 26, 4, 0, 0, 0, loc), time.Date(2026, 11, 27, 4, 0, 0, 0, loc)},
		{time.Date(2026, 11, 30, 23, 0, 0, 0, loc), time.Date(2026, 12, 1, 4, 0, 0, 0, loc)},
	} {
		got, err := NextRun(tt.now, "04:00")
		if err != nil || !got.Equal(tt.want) {
			t.Errorf("NextRun(%v) = %v %v, want %v", tt.now, got, err, tt.want)
		}
	}
	if _, err := NextRun(time.Now(), "25:00"); err == nil {
		t.Error("expected error")
	}
}

func TestDailyCatchUpAndTrigger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, d := newCollector(t, &fakeRecorder{})
	c.Now = nil // real clock
	c.Cfg.EPG.RetentionHours = 24 * 365
	d.UpsertChannels(ctx, []model.Channel{{Type: config.GR, Channel: "27", NetworkID: 32736, ServiceID: 1024, Name: "NHK"}})

	runs := make(chan Result, 4)
	daily := &Daily{
		Collector: c, DB: d, DailyAt: "04:00", Log: c.Log, StartupDelay: 10 * time.Millisecond,
		OnDone: func(_ context.Context, r Result, _ error) { runs <- r },
	}
	go daily.Run(ctx)

	// 一度も成功していないので起動直後に取得する
	select {
	case r := <-runs:
		if r.Captures == 0 {
			t.Errorf("catch-up result = %s", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no catch-up run")
	}
	deadline := time.Now().Add(time.Second)
	for daily.Running() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !daily.Trigger() {
		t.Fatal("trigger refused")
	}
	select {
	case <-runs:
	case <-time.After(5 * time.Second):
		t.Fatal("no triggered run")
	}
}

// 取得に失敗した局（夜間に停波する局など）は、少し後にその局だけ取り直す
func TestDailyRetryFailed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &fakeRecorder{fail: map[string]error{"16": errors.New("cannot tune")}}
	c, d := newCollector(t, rec)
	c.Now = nil
	c.Cfg.EPG.RetentionHours = 24 * 365
	d.UpsertChannels(ctx, []model.Channel{
		{Type: config.GR, Channel: "27", NetworkID: 32736, ServiceID: 1024, Name: "NHK"},
		{Type: config.GR, Channel: "16", NetworkID: 32737, ServiceID: 1032, Name: "E"},
	})

	runs := make(chan Result, 8)
	n := 0
	daily := &Daily{
		Collector: c, DB: d, DailyAt: "04:00", Log: c.Log,
		StartupDelay: 10 * time.Millisecond, RetryInterval: 20 * time.Millisecond, MaxRetries: 2,
		OnDone: func(_ context.Context, r Result, _ error) {
			runs <- r
			// 2回目（1回目の再試行）のあとで受信できるようになる
			if n++; n == 2 {
				rec.mu.Lock()
				rec.fail = nil
				rec.mu.Unlock()
			}
		},
	}
	go daily.Run(ctx)

	next := func() Result {
		select {
		case r := <-runs:
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("no run")
		}
		return Result{}
	}
	// GR 27 と BS は取れて、GR 16 だけ失敗する
	if r := next(); r.Captures != 2 || fmt.Sprint(r.Failed) != "[16]" {
		t.Fatalf("first run = %s %v", r, r.Failed)
	}
	if r := next(); r.Captures != 0 || fmt.Sprint(r.Failed) != "[16]" {
		t.Fatalf("retry 1 = %s %v", r, r.Failed)
	}
	if r := next(); r.Captures != 1 || len(r.Failed) != 0 {
		t.Fatalf("retry 2 = %s %v", r, r.Failed)
	}
	// 再試行では失敗した局だけを取る
	rec.mu.Lock()
	var chs []string
	for _, o := range rec.opts {
		chs = append(chs, o.Channel)
	}
	rec.mu.Unlock()
	if got := fmt.Sprint(chs[len(chs)-2:]); got != "[16 16]" || len(chs) != 5 {
		t.Errorf("captured %v", chs)
	}
	if job, _, _ := d.LastEpgJob(ctx); job.Status != "done" {
		t.Errorf("last job = %+v", job)
	}
	select {
	case r := <-runs:
		t.Errorf("unexpected run %s", r)
	case <-time.After(100 * time.Millisecond):
	}
}

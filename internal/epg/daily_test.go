package epg

import (
	"context"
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

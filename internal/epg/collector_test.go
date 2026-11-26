package epg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/epgdump"
	"videoserver/internal/model"
	"videoserver/internal/recpt1"
	"videoserver/internal/tuner"
)

type fakeRecorder struct {
	mu   sync.Mutex
	opts []recpt1.Options
	fail map[string]error
}

func (f *fakeRecorder) Record(_ context.Context, o recpt1.Options) error {
	f.mu.Lock()
	f.opts = append(f.opts, o)
	err := f.fail[o.Channel]
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return os.WriteFile(o.Output, []byte(o.Channel), 0o644)
}

// fakeDumper returns a testdata fixture chosen by the TS content (= channel).
type fakeDumper struct{ fixtures map[string]string }

func (f fakeDumper) Dump(_ context.Context, ts string) ([]epgdump.Channel, error) {
	b, err := os.ReadFile(ts)
	if err != nil {
		return nil, err
	}
	fx, err := os.Open("../epgdump/testdata/" + f.fixtures[string(b)])
	if err != nil {
		return nil, err
	}
	defer fx.Close()
	return epgdump.Parse(fx)
}

func newCollector(t *testing.T, rec *fakeRecorder) (*Collector, *db.DB) {
	t.Helper()
	d, err := db.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	cfg := config.Default()
	cfg.Tuners = []config.Tuner{
		{Device: "s0", Types: []config.BroadcastType{config.BS}},
		{Device: "t0", Types: []config.BroadcastType{config.GR}},
		{Device: "t1", Types: []config.BroadcastType{config.GR}},
	}
	cfg.Paths.TmpDir = t.TempDir()
	cfg.EPG.BSChannels = []string{"BS15_0"}
	// fixtures are from 2026-11-25 15:00 JST; keep them within retention
	now := time.Date(2026, 11, 25, 18, 0, 0, 0, time.Local)
	return &Collector{
		Cfg: cfg, DB: d, Tuners: tuner.NewManager(cfg.Tuners), Recpt1: rec,
		Epgdump: fakeDumper{map[string]string{"27": "gr27.json", "BS15_0": "bs15.json", "16": "gr27.json"}},
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:     func() time.Time { return now },
	}, d
}

func TestRunGRAndBS(t *testing.T) {
	ctx := context.Background()
	rec := &fakeRecorder{}
	c, d := newCollector(t, rec)
	if _, err := d.UpsertChannels(ctx, []model.Channel{
		{Type: config.GR, Channel: "27", NetworkID: 32736, TransportStreamID: 32736, ServiceID: 1024, Name: "NHK"},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := c.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Captures != 2 || len(res.Failed) != 0 {
		t.Errorf("result = %s", res)
	}
	// gr27: 1024 x2 + 1025 x1, bs15: 101 + 141 (700 is data → skipped)
	if res.Stats.Inserted != 5 {
		t.Errorf("inserted = %d, want 5", res.Stats.Inserted)
	}
	got := map[int]string{}
	for _, ch := range res.NewChannels {
		got[ch.ServiceID] = ch.Channel
	}
	want := map[int]string{1025: "27", 101: "BS15_0", 141: "BS13_0"}
	if len(got) != len(want) {
		t.Errorf("new channels = %v, want %v", got, want)
	}
	for sid, ch := range want {
		if got[sid] != ch {
			t.Errorf("new channel sid %d = %q, want %q", sid, got[sid], ch)
		}
	}
	for _, o := range rec.opts {
		if o.Channel == "27" && (o.Device != "t0" && o.Device != "t1" || o.Duration != 60*time.Second) {
			t.Errorf("GR capture opts = %+v", o)
		}
		if o.Channel == "BS15_0" && o.Device != "s0" {
			t.Errorf("BS capture opts = %+v", o)
		}
		if o.B25 {
			t.Error("EPG capture must not need B-CAS")
		}
	}

	p, err := d.GetProgram(ctx, model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: 20897})
	if err != nil {
		t.Fatal(err)
	}
	if p.Genre == "" || len(p.Extended) != 2 || p.Video != "HD 16:9" {
		t.Errorf("program = %+v", p)
	}

	job, ok, _ := d.LastEpgJob(ctx)
	if !ok || job.Status != "done" || !strings.Contains(job.Detail, "inserted=5") {
		t.Errorf("job = %+v", job)
	}

	// second run: nothing new, everything updated
	res, err = c.Run(ctx)
	if err != nil || res.Stats.Inserted != 0 || res.Stats.Updated != 5 || len(res.NewChannels) != 0 {
		t.Errorf("second run = %s, %v", res, err)
	}
}

func TestRunPartialFailure(t *testing.T) {
	ctx := context.Background()
	rec := &fakeRecorder{fail: map[string]error{"16": recpt1.ErrCannotTune}}
	c, d := newCollector(t, rec)
	d.UpsertChannels(ctx, []model.Channel{
		{Type: config.GR, Channel: "27", NetworkID: 32736, ServiceID: 1024, Name: "NHK"},
		{Type: config.GR, Channel: "16", NetworkID: 32391, ServiceID: 23608, Name: "MX"},
	})
	res, err := c.Run(ctx, config.GR)
	if !errors.Is(err, recpt1.ErrCannotTune) {
		t.Errorf("err = %v", err)
	}
	if res.Captures != 1 || len(res.Failed) != 1 || res.Failed[0] != "16" || res.Stats.Inserted != 3 {
		t.Errorf("result = %s failed=%v", res, res.Failed)
	}
	if job, _, _ := d.LastEpgJob(ctx); job.Status != "partial" {
		t.Errorf("job status = %s", job.Status)
	}
}

func TestRunNothingToCollect(t *testing.T) {
	c, _ := newCollector(t, &fakeRecorder{})
	if _, err := c.Run(context.Background(), config.GR); err == nil {
		t.Error("expected error without channels")
	}
}

// preemptingRecorder fails the first capture of a channel as if a recording took the tuner.
type preemptingRecorder struct {
	fakeRecorder
	preempted map[string]bool
}

func (p *preemptingRecorder) Record(ctx context.Context, o recpt1.Options) error {
	p.mu.Lock()
	first := !p.preempted[o.Channel]
	p.preempted[o.Channel] = true
	p.mu.Unlock()
	if first {
		return fmt.Errorf("recpt1 stopped: %w", tuner.ErrPreempted)
	}
	return p.fakeRecorder.Record(ctx, o)
}

func TestRetryAfterPreemption(t *testing.T) {
	ctx := context.Background()
	rec := &preemptingRecorder{preempted: map[string]bool{}}
	c, d := newCollector(t, &rec.fakeRecorder)
	c.Recpt1 = rec
	d.UpsertChannels(ctx, []model.Channel{{Type: config.GR, Channel: "27", NetworkID: 32736, ServiceID: 1024, Name: "NHK"}})
	res, err := c.Run(ctx, config.GR)
	if err != nil || res.Captures != 1 || len(res.Failed) != 0 || res.Stats.Inserted != 3 {
		t.Errorf("result = %s err = %v", res, err)
	}
}

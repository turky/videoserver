package recorder

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/disk"
	"videoserver/internal/model"
	"videoserver/internal/recpt1"
	"videoserver/internal/tuner"
)

type fakeRecpt1 struct {
	mu       sync.Mutex
	opts     []recpt1.Options
	started  time.Time
	stopped  time.Time
	failWith error // return immediately with this error
	noData   bool  // write nothing before failing
}

func (f *fakeRecpt1) Record(ctx context.Context, o recpt1.Options) error {
	f.mu.Lock()
	f.opts = append(f.opts, o)
	f.started = time.Now()
	f.mu.Unlock()
	if o.Output != "-" || o.Stdout == nil {
		return errors.New("fake: expected output to stdout")
	}
	if !f.noData {
		if _, err := o.Stdout.Write([]byte("TS")); err != nil {
			return err
		}
	}
	if f.failWith != nil {
		return f.failWith
	}
	<-ctx.Done()
	f.mu.Lock()
	f.stopped = time.Now()
	f.mu.Unlock()
	return context.Cause(ctx)
}

func (f *fakeRecpt1) times() (started, stopped time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started, f.stopped
}

var testTuners = []config.Tuner{
	{Device: "s0", Types: []config.BroadcastType{config.BS}},
	{Device: "t0", Types: []config.BroadcastType{config.GR}},
	{Device: "t1", Types: []config.BroadcastType{config.GR}},
}

func newService(t *testing.T, rec *fakeRecpt1) (*Service, *db.DB) {
	t.Helper()
	d, err := db.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	_, err = d.UpsertChannels(context.Background(), []model.Channel{
		{Type: config.GR, Channel: "27", NetworkID: 32736, TransportStreamID: 32736, ServiceID: 1024, Name: "ＮＨＫ総合１・東京"},
		{Type: config.GR, Channel: "26", NetworkID: 32736, TransportStreamID: 32736, ServiceID: 1032, Name: "Eテレ"},
		{Type: config.GR, Channel: "25", NetworkID: 32737, TransportStreamID: 32737, ServiceID: 1040, Name: "日テレ"},
		{Type: config.BS, Channel: "BS15_0", NetworkID: 4, TransportStreamID: 16625, ServiceID: 101, Name: "NHK BS"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Service{
		DB: d, Tuners: tuner.NewManager(testTuners), Recpt1: rec,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Dir: t.TempDir(), PreMargin: 100 * time.Millisecond, Poll: 50 * time.Millisecond,
	}, d
}

func addProgram(t *testing.T, d *db.DB, nid, sid, eid int, start time.Time, dur time.Duration, title string) model.ProgramKey {
	t.Helper()
	k := model.ProgramKey{NetworkID: nid, ServiceID: sid, EventID: eid}
	if _, err := d.UpsertPrograms(context.Background(), []model.Program{{ProgramKey: k, Start: start, End: start.Add(dur), Title: title}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return k
}

func runService(t *testing.T, s *Service) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func waitStatus(t *testing.T, d *db.DB, id int64, want model.ReservationStatus) model.Reservation {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r, err := d.GetReservation(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status == want {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("reservation %d status = %s (%s), want %s", id, r.Status, r.Note, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRecordOnTime(t *testing.T) {
	rec := &fakeRecpt1{}
	s, d := newService(t, rec)
	// EPGの時刻は秒単位
	start := time.Now().Truncate(time.Second).Add(time.Second)
	k := addProgram(t, d, 32736, 1024, 1, start, time.Second, "ニュース/気象")
	r, conflicts, err := s.Reserve(context.Background(), k)
	if err != nil || len(conflicts) != 0 {
		t.Fatalf("reserve: %v %v", err, conflicts)
	}
	defer runService(t, s)()

	waitStatus(t, d, r.ID, model.StatusDone)
	started, _ := rec.times()
	if got := started.Sub(start); got > 50*time.Millisecond || got < -150*time.Millisecond {
		t.Errorf("started %v relative to program start (want about -PreMargin)", got)
	}
	o := rec.opts[0]
	if !o.B25 || !o.Strip || o.Duration != 0 || len(o.SIDs) != 1 || o.SIDs[0] != 1024 || o.Channel != "27" || !strings.HasPrefix(o.Device, "t") {
		t.Errorf("recpt1 opts = %+v", o)
	}
	recs, _ := d.ListRecordings(context.Background(), 10)
	if len(recs) != 1 || !strings.HasSuffix(recs[0].Path, "_ＮＨＫ総合１・東京_ニュース_気象.ts") {
		t.Fatalf("recordings = %+v", recs)
	}
	if recs[0].Status != model.StatusDone || recs[0].Size != 2 {
		t.Errorf("recordings = %+v", recs)
	}
}

func TestEndExtendedWhileRecording(t *testing.T) {
	rec := &fakeRecpt1{}
	s, d := newService(t, rec)
	start := time.Now().Truncate(time.Second)
	k := addProgram(t, d, 32736, 1024, 1, start, 2*time.Second, "野球")
	r, _, _ := s.Reserve(context.Background(), k)
	defer runService(t, s)()
	waitStatus(t, d, r.ID, model.StatusRecording)

	// EPG更新で延長
	addProgram(t, d, 32736, 1024, 1, start, 3*time.Second, "野球")
	changed, err := d.SyncReservationTimes(context.Background())
	if err != nil || len(changed) != 1 {
		t.Fatalf("sync: %v %v", changed, err)
	}
	s.ApplyTimeChanges(changed)
	waitStatus(t, d, r.ID, model.StatusDone)
	_, stopped := rec.times()
	if got := stopped.Sub(start); got < 2900*time.Millisecond || got > 3300*time.Millisecond {
		t.Errorf("stopped %v after program start, want about 3s (extended end)", got)
	}
}

func TestCancel(t *testing.T) {
	rec := &fakeRecpt1{}
	s, d := newService(t, rec)
	ctx := context.Background()
	future, _, _ := s.Reserve(ctx, addProgram(t, d, 32736, 1024, 1, time.Now().Add(time.Hour), time.Hour, "future"))
	running, _, _ := s.Reserve(ctx, addProgram(t, d, 32736, 1032, 2, time.Now(), time.Hour, "now"))
	defer runService(t, s)()
	waitStatus(t, d, running.ID, model.StatusRecording)

	if err := s.Cancel(ctx, future.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(ctx, running.ID); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, d, future.ID, model.StatusCancelled)
	waitStatus(t, d, running.ID, model.StatusCancelled)
	if err := s.Cancel(ctx, running.ID); !errors.Is(err, ErrNotActive) {
		t.Errorf("second cancel err = %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	recs, _ := d.ListRecordings(ctx, 10)
	if len(recs) != 1 || recs[0].Status != model.StatusCancelled {
		t.Errorf("recordings = %+v", recs)
	}
}

func TestCancelFromOtherProcess(t *testing.T) {
	s, d := newService(t, &fakeRecpt1{})
	r, _, _ := s.Reserve(context.Background(), addProgram(t, d, 32736, 1024, 1, time.Now(), time.Hour, "now"))
	defer runService(t, s)()
	waitStatus(t, d, r.ID, model.StatusRecording)
	// CLI が DB だけを書き換えた場合も、ポーリングで止まる
	d.SetReservationStatus(context.Background(), r.ID, model.StatusCancelled, "cli", model.StatusRecording)
	deadline := time.Now().Add(2 * time.Second)
	for s.String() != "recorder(active=0)" {
		if time.Now().After(deadline) {
			t.Fatal("recording did not stop")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// recpt1 が途中で終わっても、終了時刻まで同じファイルに追記で録り直す
func TestRecpt1FailsEarlyIsRestarted(t *testing.T) {
	rec := &fakeRecpt1{failWith: errors.New("signal lost")}
	s, d := newService(t, rec)
	s.RetryDelay = 100 * time.Millisecond
	start := time.Now().Truncate(time.Second)
	r, _, _ := s.Reserve(context.Background(), addProgram(t, d, 32736, 1024, 1, start, 2*time.Second, "x"))
	defer runService(t, s)()
	got := waitStatus(t, d, r.ID, model.StatusDone)
	if !strings.Contains(got.Note, "restarted") || !strings.Contains(got.Note, "signal lost") {
		t.Errorf("note = %q", got.Note)
	}
	rec.mu.Lock()
	n := len(rec.opts)
	rec.mu.Unlock()
	recs, _ := d.ListRecordings(context.Background(), 10)
	// 100ms, 200ms, 400ms, 800ms... と間隔を空けて数回
	if n < 3 || len(recs) != 1 || recs[0].Size != int64(2*n) {
		t.Errorf("attempts=%d recordings=%+v", n, recs)
	}
}

// 一度も録れなかったら失敗
func TestRecpt1NeverRecords(t *testing.T) {
	rec := &fakeRecpt1{failWith: recpt1.ErrCannotTune, noData: true}
	s, d := newService(t, rec)
	s.RetryDelay = 100 * time.Millisecond
	start := time.Now().Truncate(time.Second)
	r, _, _ := s.Reserve(context.Background(), addProgram(t, d, 32736, 1024, 1, start, time.Second, "x"))
	defer runService(t, s)()
	got := waitStatus(t, d, r.ID, model.StatusFailed)
	if !strings.Contains(got.Note, "cannot tune") {
		t.Errorf("note = %q", got.Note)
	}
}

func TestDiskFull(t *testing.T) {
	s, d := newService(t, &fakeRecpt1{})
	var free atomic.Uint64
	free.Store(5e9)
	s.DiskStat = func(dir string) (disk.Usage, error) {
		return disk.Usage{Path: dir, Total: 1e12, Free: free.Load()}, nil
	}
	s.MinFree, s.StopFree = 10e9, 1e9
	ctx := context.Background()

	// 空きが足りなければ始めない
	r1, _, _ := s.Reserve(ctx, addProgram(t, d, 32736, 1024, 1, time.Now(), time.Hour, "a"))
	stop := runService(t, s)
	if got := waitStatus(t, d, r1.ID, model.StatusFailed); !strings.Contains(got.Note, "disk space") {
		t.Errorf("note = %q", got.Note)
	}
	stop()

	// 録画中に空きが減ったら止める
	free.Store(20e9)
	r2, _, _ := s.Reserve(ctx, addProgram(t, d, 32736, 1032, 2, time.Now(), time.Hour, "b"))
	defer runService(t, s)()
	waitStatus(t, d, r2.ID, model.StatusRecording)
	free.Store(5e8)
	s.Notify()
	if got := waitStatus(t, d, r2.ID, model.StatusFailed); !strings.Contains(got.Note, "disk space") {
		t.Errorf("note = %q", got.Note)
	}
}

func TestReserveErrors(t *testing.T) {
	s, d := newService(t, &fakeRecpt1{})
	ctx := context.Background()
	if _, _, err := s.Reserve(ctx, model.ProgramKey{NetworkID: 1, ServiceID: 2, EventID: 3}); !errors.Is(err, ErrProgramNotFound) {
		t.Errorf("not found err = %v", err)
	}
	past := addProgram(t, d, 32736, 1024, 1, time.Now().Add(-2*time.Hour), time.Hour, "past")
	if _, _, err := s.Reserve(ctx, past); !errors.Is(err, ErrProgramEnded) {
		t.Errorf("ended err = %v", err)
	}
	k := addProgram(t, d, 32736, 1024, 2, time.Now().Add(time.Hour), time.Hour, "f")
	s.Reserve(ctx, k)
	if _, _, err := s.Reserve(ctx, k); !errors.Is(err, db.ErrAlreadyReserved) {
		t.Errorf("dup err = %v", err)
	}
}

func TestConflicts(t *testing.T) {
	s, d := newService(t, &fakeRecpt1{})
	ctx := context.Background()
	t0 := time.Now().Add(time.Hour).Truncate(time.Hour)
	// GRチューナーは2基
	_, c1, _ := s.Reserve(ctx, addProgram(t, d, 32736, 1024, 1, t0, time.Hour, "A"))
	_, c2, _ := s.Reserve(ctx, addProgram(t, d, 32736, 1032, 2, t0.Add(30*time.Minute), time.Hour, "B"))
	// 直後に始まる番組は重ならない
	_, c3, _ := s.Reserve(ctx, addProgram(t, d, 32737, 1040, 3, t0.Add(time.Hour), 30*time.Minute, "C"))
	// BSは別のチューナー
	_, c4, _ := s.Reserve(ctx, addProgram(t, d, 4, 101, 4, t0, 2*time.Hour, "BS"))
	if len(c1)+len(c2)+len(c3)+len(c4) != 0 {
		t.Fatalf("unexpected conflicts: %v %v %v %v", c1, c2, c3, c4)
	}
	// 3つ目のGRが同時刻に重なる → 競合
	_, c5, err := s.Reserve(ctx, addProgram(t, d, 32737, 1040, 5, t0.Add(45*time.Minute), 10*time.Minute, "D"))
	if err != nil || len(c5) != 2 {
		t.Errorf("conflicts = %+v %v", c5, err)
	}
}

func TestRecoverAndMissed(t *testing.T) {
	s, d := newService(t, &fakeRecpt1{})
	ctx := context.Background()
	stale, _ := d.CreateReservation(ctx, model.Reservation{ProgramKey: model.ProgramKey{NetworkID: 32736, ServiceID: 1024, EventID: 1}, Type: config.GR, Title: "stale", Start: time.Now().Add(-time.Hour), End: time.Now().Add(time.Hour)})
	d.SetReservationStatus(ctx, stale.ID, model.StatusRecording, "")
	missed, _ := d.CreateReservation(ctx, model.Reservation{ProgramKey: model.ProgramKey{NetworkID: 32736, ServiceID: 1024, EventID: 2}, Type: config.GR, Title: "missed", Start: time.Now().Add(-2 * time.Hour), End: time.Now().Add(-time.Hour)})
	defer runService(t, s)()
	// 終了前の録画中だった予約は録画を再開する
	waitStatus(t, d, stale.ID, model.StatusRecording)
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if recs, _ := d.ListRecordings(ctx, 10); len(recs) == 1 {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("recordings = %+v", recs)
		}
	}
	if r := waitStatus(t, d, missed.ID, model.StatusFailed); !strings.Contains(r.Note, "missed") {
		t.Errorf("missed note = %q", r.Note)
	}
}

func TestShutdownStopsRecording(t *testing.T) {
	rec := &fakeRecpt1{}
	s, d := newService(t, rec)
	r, _, _ := s.Reserve(context.Background(), addProgram(t, d, 32736, 1024, 1, time.Now(), time.Hour, "x"))
	stop := runService(t, s)
	waitStatus(t, d, r.ID, model.StatusRecording)
	stop() // returns only after the recording goroutine finished
	// 次の起動で続きを録るため、予約に戻る
	got, _ := d.GetReservation(context.Background(), r.ID)
	if got.Status != model.StatusScheduled || !strings.Contains(got.Note, "shutdown") {
		t.Errorf("after shutdown = %s %q", got.Status, got.Note)
	}
	recs, _ := d.ListRecordings(context.Background(), 10)
	if len(recs) != 1 || recs[0].Status != model.StatusFailed {
		t.Errorf("recordings = %+v", recs)
	}
}

func TestSanitize(t *testing.T) {
	for in, want := range map[string]string{
		"ニュース/気象\n": "ニュース_気象",
		"Ｊ　ＳＰＯＲＴＳ":  "Ｊ ＳＰＯＲＴＳ",
		"..":        "_",
		"あいうえお":     "あい", // 6 bytes max → 2 runes
	} {
		max := 200
		if in == "あいうえお" {
			max = 7
		}
		if got := sanitize(in, max); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

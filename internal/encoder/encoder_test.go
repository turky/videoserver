package encoder

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/model"
)

// fakeFFmpeg writes a shell script standing in for ffmpeg: it prints
// progress, runs body, then writes "MP4" to the last argument.
func fakeFFmpeg(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	script := "#!/bin/sh\nfor a; do dst=$a; done\necho out_time_us=30000000\necho progress=continue\n" + body + "\nprintf MP4 > \"$dst\"\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func setup(t *testing.T, ffmpeg string) (*Service, *db.DB, model.Recording) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	res, err := d.CreateReservation(ctx, model.Reservation{
		ProgramKey: model.ProgramKey{NetworkID: 1, ServiceID: 2, EventID: 3}, Type: config.GR, Title: "x",
		Start: time.Now().Add(-time.Hour), End: time.Now().Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := filepath.Join(t.TempDir(), "20261127-1000_局_番組.ts")
	os.WriteFile(ts, []byte("TS"), 0o644)
	id, err := d.CreateRecording(ctx, model.Recording{ReservationID: res.ID, Path: ts, Device: "t0", StartedAt: time.Now().Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	d.FinishRecording(ctx, id, model.StatusDone, 2, "")
	rec, _ := d.GetRecording(ctx, id)
	s := &Service{DB: d, FFmpeg: ffmpeg, OutputArgs: []string{"-c:v", "libx264"}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return s, d, rec
}

func run(t *testing.T, s *Service) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func waitEncode(t *testing.T, d *db.DB, id int64, want model.EncodeStatus) model.Recording {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r, err := d.GetRecording(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Encode.Status == want {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("encode status = %q (%s), want %q", r.Encode.Status, r.Encode.Error, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEncode(t *testing.T) {
	s, d, rec := setup(t, fakeFFmpeg(t, ""))
	defer run(t, s)()
	if err := s.Enqueue(context.Background(), rec.ID); err != nil {
		t.Fatal(err)
	}
	got := waitEncode(t, d, rec.ID, model.EncodeDone)
	want := strings.TrimSuffix(rec.Path, ".ts") + ".mp4"
	if got.Encode.Path != want || got.Encode.Size != 3 || got.Encode.EncodedAt.IsZero() {
		t.Errorf("encode = %+v", got.Encode)
	}
	if _, err := os.Stat(want + ".part"); !os.IsNotExist(err) {
		t.Errorf("temporary file left: %v", err)
	}
	// もう一度エンコードすると別名で作る
	if err := s.Enqueue(context.Background(), rec.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	got = waitEncode(t, d, rec.ID, model.EncodeDone)
	if !strings.HasSuffix(got.Encode.Path, "-2.mp4") {
		t.Errorf("second encode path = %s", got.Encode.Path)
	}
}

func TestEncodeToDir(t *testing.T) {
	s, d, rec := setup(t, fakeFFmpeg(t, ""))
	s.Dir = filepath.Join(t.TempDir(), "mp4", "sub") // 無ければ作る
	defer run(t, s)()
	if err := s.Enqueue(context.Background(), rec.ID); err != nil {
		t.Fatal(err)
	}
	got := waitEncode(t, d, rec.ID, model.EncodeDone)
	want := filepath.Join(s.Dir, "20261127-1000_局_番組.mp4")
	if got.Encode.Path != want {
		t.Errorf("path = %s, want %s", got.Encode.Path, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Error(err)
	}
}

func TestEncodeArgs(t *testing.T) {
	s := &Service{InputArgs: []string{"-probesize", "10M"}, OutputArgs: []string{"-c:v", "libx264"}}
	got := strings.Join(s.Args("in.ts", "out.mp4.part"), " ")
	if !strings.Contains(got, "-progress pipe:1") || !strings.HasSuffix(got, "-probesize 10M -i in.ts -c:v libx264 -f mp4 out.mp4.part") {
		t.Errorf("args = %s", got)
	}
}

func TestEncodeFailure(t *testing.T) {
	s, d, rec := setup(t, fakeFFmpeg(t, "echo 'Invalid data found' >&2; exit 1"))
	defer run(t, s)()
	s.Enqueue(context.Background(), rec.ID)
	got := waitEncode(t, d, rec.ID, model.EncodeFailed)
	if !strings.Contains(got.Encode.Error, "Invalid data found") {
		t.Errorf("error = %q", got.Encode.Error)
	}
}

func TestCancelAndShutdown(t *testing.T) {
	s, d, rec := setup(t, fakeFFmpeg(t, "sleep 5"))
	stop := run(t, s)
	ctx := context.Background()
	s.Enqueue(ctx, rec.ID)
	waitEncode(t, d, rec.ID, model.EncodeRunning)
	// 進み具合: 録画1分のうち30秒
	deadline := time.Now().Add(2 * time.Second)
	for p, _ := s.Progress(rec.ID); p < 0.49; p, _ = s.Progress(rec.ID) {
		if time.Now().After(deadline) {
			t.Fatalf("progress = %v", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := s.Cancel(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	waitEncode(t, d, rec.ID, model.EncodeCancelled)
	if err := s.Cancel(ctx, rec.ID); err != ErrNotActive {
		t.Errorf("second cancel = %v", err)
	}

	// サーバー停止で中断したものは待ち行列に戻り、次の起動でやり直す
	s.Enqueue(ctx, rec.ID)
	waitEncode(t, d, rec.ID, model.EncodeRunning)
	stop()
	if r, _ := d.GetRecording(ctx, rec.ID); r.Encode.Status != model.EncodeQueued {
		t.Errorf("after shutdown = %q", r.Encode.Status)
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(rec.Path), "*.part"))
	if len(matches) != 0 {
		t.Errorf("partial files left: %v", matches)
	}
}

func TestEnqueueErrors(t *testing.T) {
	s, d, rec := setup(t, fakeFFmpeg(t, ""))
	ctx := context.Background()
	if err := s.Enqueue(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Enqueue(ctx, rec.ID); err != ErrAlreadyQueued {
		t.Errorf("twice = %v", err)
	}
	// 待ち行列にあるものは DB だけで取り消せる
	if err := s.Cancel(ctx, rec.ID); err != nil {
		t.Errorf("cancel queued = %v", err)
	}
	os.Remove(rec.Path)
	if err := s.Enqueue(ctx, rec.ID); err != ErrNoSource {
		t.Errorf("no source = %v", err)
	}
	id, _ := d.CreateRecording(ctx, model.Recording{ReservationID: rec.ReservationID, Path: rec.Path, Device: "t0", StartedAt: time.Now()})
	if err := s.Enqueue(ctx, id); err != ErrNotFinished {
		t.Errorf("recording = %v", err)
	}
}

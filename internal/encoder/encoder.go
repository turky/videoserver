// Package encoder converts recorded TS files to MP4 with ffmpeg.
//
// Requests are queued in the database (recordings.encode_status), so the
// queue survives restarts; at most Concurrency ffmpeg processes run at once,
// at a low CPU priority so that recordings are not disturbed.
package encoder

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"videoserver/internal/db"
	"videoserver/internal/model"
)

var (
	ErrNotFinished   = errors.New("recording is still in progress")
	ErrNoSource      = errors.New("TS file not found")
	ErrAlreadyQueued = errors.New("encode already queued or running")
	ErrNotActive     = errors.New("encode is not queued or running")
)

// stop causes of a running encode
var (
	errCancelled = errors.New("cancelled by user")
	errShutdown  = errors.New("server shutting down")
)

type Service struct {
	DB     *db.DB
	FFmpeg string // ffmpeg のパス
	// InputArgs は -i の前、OutputArgs は -i <ts> と出力ファイルの間に入る
	InputArgs   []string
	OutputArgs  []string
	Concurrency int    // 同時に動かす ffmpeg の数（既定 1）
	Nice        int    // ffmpeg の nice 値（既定 10。録画の邪魔をしないように）
	Dir         string // MP4 の保存先。空なら TS と同じディレクトリ
	Log         *slog.Logger

	once sync.Once
	mu   sync.Mutex
	jobs map[int64]*job
	wake chan struct{}
}

type job struct {
	cancel   context.CancelCauseFunc
	progress float64 // 0..1
}

func (s *Service) init() {
	s.once.Do(func() {
		s.jobs = map[int64]*job{}
		s.wake = make(chan struct{}, 1)
		if s.Concurrency <= 0 {
			s.Concurrency = 1
		}
		if s.FFmpeg == "" {
			s.FFmpeg = "ffmpeg"
		}
		if s.Nice == 0 {
			s.Nice = 10
		}
	})
}

func (s *Service) notify() {
	s.init()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Enqueue requests an MP4 encode of a finished recording.
func (s *Service) Enqueue(ctx context.Context, id int64) error {
	r, err := s.DB.GetRecording(ctx, id)
	if err != nil {
		return err
	}
	if r.Status == model.StatusRecording {
		return ErrNotFinished
	}
	if r.Encode.Status.Active() {
		return ErrAlreadyQueued
	}
	if _, err := os.Stat(r.Path); err != nil {
		return ErrNoSource
	}
	ok, err := s.DB.SetEncode(ctx, id, model.Encode{Status: model.EncodeQueued},
		model.EncodeNone, model.EncodeDone, model.EncodeFailed, model.EncodeCancelled)
	if err != nil {
		return err
	}
	if !ok {
		return ErrAlreadyQueued
	}
	s.Log.Info("encode queued", "recording", id)
	s.notify()
	return nil
}

// Cancel stops a queued or running encode.
func (s *Service) Cancel(ctx context.Context, id int64) error {
	s.init()
	ok, err := s.DB.SetEncode(ctx, id, model.Encode{Status: model.EncodeCancelled, Error: "cancelled by user"}, model.EncodeQueued)
	if err != nil || ok {
		return err
	}
	s.mu.Lock()
	j := s.jobs[id]
	s.mu.Unlock()
	if j == nil {
		return ErrNotActive
	}
	j.cancel(errCancelled)
	return nil
}

// Progress returns the progress (0..1) of a running encode.
func (s *Service) Progress(id int64) (float64, bool) {
	s.init()
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return 0, false
	}
	return j.progress, true
}

// Run processes the queue until ctx is done. Encodes interrupted by the
// shutdown are queued again and restart from the beginning next time.
func (s *Service) Run(ctx context.Context) error {
	s.init()
	// 前回の実行中に止まったものはやり直す
	stale, err := s.DB.ListRecordingsByEncodeStatus(ctx, model.EncodeRunning)
	if err != nil {
		return err
	}
	for _, r := range stale {
		s.DB.SetEncode(ctx, r.ID, model.Encode{Status: model.EncodeQueued}, model.EncodeRunning)
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, s.Concurrency)
	for {
		for len(sem) < cap(sem) {
			r, ok, err := s.next(ctx)
			if err != nil {
				s.Log.Error("encode queue", "err", err)
				break
			}
			if !ok {
				break
			}
			jctx, cancel := context.WithCancelCause(ctx)
			j := &job{cancel: cancel}
			s.mu.Lock()
			s.jobs[r.ID] = j
			s.mu.Unlock()
			sem <- struct{}{}
			wg.Go(func() {
				defer func() {
					cancel(nil)
					s.mu.Lock()
					delete(s.jobs, r.ID)
					s.mu.Unlock()
					<-sem
					s.notify()
				}()
				s.encode(jctx, r, j)
			})
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case <-s.wake:
		}
	}
}

// next marks the oldest queued encode as running and returns it.
func (s *Service) next(ctx context.Context) (model.Recording, bool, error) {
	queued, err := s.DB.ListRecordingsByEncodeStatus(ctx, model.EncodeQueued)
	if err != nil || ctx.Err() != nil {
		return model.Recording{}, false, err
	}
	for _, r := range queued {
		ok, err := s.DB.SetEncode(ctx, r.ID, model.Encode{Status: model.EncodeRunning}, model.EncodeQueued)
		if err != nil {
			return model.Recording{}, false, err
		}
		if ok {
			return r, true, nil
		}
	}
	return model.Recording{}, false, nil
}

func (s *Service) encode(ctx context.Context, r model.Recording, j *job) {
	bg := context.WithoutCancel(ctx)
	out := outputPath(s.Dir, r.Path)
	tmp := out + ".part"
	start := time.Now()
	s.Log.Info("encode started", "recording", r.ID, "src", r.Path, "dst", out)

	err := os.MkdirAll(filepath.Dir(out), 0o755)
	if err == nil {
		err = s.run(ctx, r, tmp, j)
	}
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errShutdown) || (ctx.Err() != nil && !errors.Is(cause, errCancelled)):
		os.Remove(tmp)
		s.DB.SetEncode(bg, r.ID, model.Encode{Status: model.EncodeQueued}, model.EncodeRunning)
		s.Log.Info("encode interrupted, will restart", "recording", r.ID)
		return
	case errors.Is(cause, errCancelled):
		os.Remove(tmp)
		s.DB.SetEncode(bg, r.ID, model.Encode{Status: model.EncodeCancelled, Error: "cancelled by user"}, model.EncodeRunning)
		s.Log.Info("encode cancelled", "recording", r.ID)
		return
	case err == nil:
		err = os.Rename(tmp, out)
	}
	if err != nil {
		os.Remove(tmp)
		s.DB.SetEncode(bg, r.ID, model.Encode{Status: model.EncodeFailed, Error: err.Error()}, model.EncodeRunning)
		s.Log.Error("encode failed", "recording", r.ID, "err", err)
		return
	}
	var size int64
	if fi, err := os.Stat(out); err == nil {
		size = fi.Size()
	}
	s.DB.SetEncode(bg, r.ID, model.Encode{Status: model.EncodeDone, Path: out, Size: size, EncodedAt: time.Now()}, model.EncodeRunning)
	s.Log.Info("encode done", "recording", r.ID, "dst", out, "size_mb", size/1e6, "elapsed", time.Since(start).Round(time.Second))
}

// Args builds the ffmpeg command line.
func (s *Service) Args(src, dst string) []string {
	a := []string{"-hide_banner", "-nostdin", "-nostats", "-loglevel", "error", "-progress", "pipe:1", "-y"}
	a = append(a, s.InputArgs...)
	a = append(a, "-i", src)
	a = append(a, s.OutputArgs...)
	return append(a, "-f", "mp4", dst)
}

func (s *Service) run(ctx context.Context, r model.Recording, dst string, j *job) error {
	if _, err := os.Stat(r.Path); err != nil {
		return ErrNoSource
	}
	cmd := exec.CommandContext(ctx, s.FFmpeg, s.Args(r.Path, dst)...)
	// 子プロセスごと止められるように別のプロセスグループで動かす
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	var stderr tail
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, s.Nice)

	// 進み具合: 録画の長さに対する出力済みの時間
	total := r.EndedAt.Sub(r.StartedAt)
	readProgress(stdout, func(done time.Duration) {
		if total > 0 {
			s.mu.Lock()
			j.progress = min(done.Seconds()/total.Seconds(), 0.99)
			s.mu.Unlock()
		}
	})
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, stderr.last())
	}
	return nil
}

// readProgress parses `-progress` output ("out_time_us=...").
func readProgress(r io.Reader, f func(time.Duration)) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok || k != "out_time_us" {
			continue
		}
		if us, err := strconv.ParseInt(v, 10, 64); err == nil && us > 0 {
			f(time.Duration(us) * time.Microsecond)
		}
	}
	io.Copy(io.Discard, r)
}

// outputPath is <dir>/<TS name>.mp4 (dir "" = next to the TS), avoiding existing files.
func outputPath(dir, ts string) string {
	if dir == "" {
		dir = filepath.Dir(ts)
	}
	name := filepath.Base(ts)
	base := filepath.Join(dir, strings.TrimSuffix(name, filepath.Ext(name)))
	p := base + ".mp4"
	for i := 2; ; i++ {
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return p
		}
		p = fmt.Sprintf("%s-%d.mp4", base, i)
	}
}

// tail keeps the last 4KiB of stderr.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = append(t.b[:0], t.b[len(t.b)-4096:]...)
	}
	return len(p), nil
}

func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := strings.TrimSpace(string(t.b))
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return s
}

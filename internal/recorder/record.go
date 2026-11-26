package recorder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"videoserver/internal/model"
	"videoserver/internal/recpt1"
	"videoserver/internal/tuner"
)

// Stop causes of a recording.
var (
	errEndReached = errors.New("end time reached")
	errCancelled  = errors.New("cancelled by user")
)

type activeRec struct {
	id    int64
	end   time.Time
	stop  context.CancelCauseFunc
	timer *time.Timer
}

func (s *Service) stopActive(id int64, cause error) {
	s.mu.Lock()
	a := s.active[id]
	s.mu.Unlock()
	if a != nil {
		a.stop(cause)
	}
}

// updateEnd moves the stop time of a running recording.
func (s *Service) updateEnd(id int64, end time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.active[id]
	if a == nil || a.end.Equal(end) {
		return
	}
	a.end = end
	a.timer.Reset(time.Until(end.Add(s.PostMargin)))
	s.Log.Info("recording end moved", "id", id, "end", end.Format("15:04:05"))
}

// start launches the recording of r unless it is already running.
func (s *Service) start(ctx context.Context, r model.Reservation) {
	s.mu.Lock()
	if _, ok := s.active[r.ID]; ok {
		s.mu.Unlock()
		return
	}
	ok, err := s.DB.SetReservationStatus(ctx, r.ID, model.StatusRecording, "", model.StatusScheduled)
	if err != nil || !ok {
		s.mu.Unlock()
		if err != nil {
			s.Log.Error("mark recording", "id", r.ID, "err", err)
		}
		return
	}
	recCtx, stop := context.WithCancelCause(ctx)
	a := &activeRec{id: r.ID, end: r.End, stop: stop}
	a.timer = time.AfterFunc(time.Until(r.End.Add(s.PostMargin)), func() { stop(errEndReached) })
	s.active[r.ID] = a
	s.mu.Unlock()

	s.wg.Go(func() {
		defer func() {
			a.timer.Stop()
			stop(context.Canceled)
			s.mu.Lock()
			delete(s.active, r.ID)
			s.mu.Unlock()
		}()
		status, note := s.record(recCtx, r)
		// ctx may already be cancelled (shutdown): still store the outcome
		bg := context.WithoutCancel(ctx)
		if _, err := s.DB.SetReservationStatus(bg, r.ID, status, note, model.StatusRecording); err != nil {
			s.Log.Error("finish reservation", "id", r.ID, "err", err)
		}
		s.Log.Info("recording finished", "id", r.ID, "title", r.Title, "status", status, "note", note)
	})
}

// record runs one recording and returns the resulting status.
func (s *Service) record(ctx context.Context, r model.Reservation) (model.ReservationStatus, string) {
	bg := context.WithoutCancel(ctx)
	ch, err := s.DB.GetChannelByService(ctx, model.ServiceKey{NetworkID: r.NetworkID, ServiceID: r.ServiceID})
	if err != nil {
		return model.StatusFailed, "channel lookup: " + err.Error()
	}

	lease, err := s.Tuners.Acquire(ctx, r.Type, tuner.PriorityRecord, "録画 "+r.Title)
	if err != nil {
		if st, note, ok := stopOutcome(ctx); ok && st != model.StatusDone {
			return st, note
		}
		return model.StatusFailed, "no free tuner: " + err.Error()
	}
	defer lease.Release()

	path, err := s.outputPath(r, ch.Name)
	if err != nil {
		return model.StatusFailed, err.Error()
	}
	recID, err := s.DB.CreateRecording(ctx, model.Recording{ReservationID: r.ID, Path: path, Device: lease.Device, StartedAt: s.Now()})
	if err != nil {
		return model.StatusFailed, err.Error()
	}
	s.Log.Info("recording started", "id", r.ID, "title", r.Title, "channel", ch.Name, "device", lease.Device, "path", path)

	// 終了時刻は可変なので recpt1 は無期限で起動し、終了時刻に SIGTERM で止める
	recErr := s.Recpt1.Record(lease.Context(), recpt1.Options{
		Device: lease.Device, Channel: ch.Channel, SIDs: []int{ch.ServiceID},
		B25: true, Strip: true, Output: path,
	})

	var size int64
	if fi, err := os.Stat(path); err == nil {
		size = fi.Size()
	}
	status, note, stopped := stopOutcome(ctx)
	switch {
	case !stopped && recErr != nil:
		status, note = model.StatusFailed, recErr.Error()
	case !stopped:
		status, note = model.StatusFailed, "recpt1 exited before the end time"
	}
	if status == model.StatusDone && size == 0 {
		status, note = model.StatusFailed, "empty file"
	}
	if err := s.DB.FinishRecording(bg, recID, status, size, note); err != nil {
		s.Log.Error("finish recording", "id", recID, "err", err)
	}
	return status, note
}

// stopOutcome maps why ctx was cancelled to a final status.
func stopOutcome(ctx context.Context) (model.ReservationStatus, string, bool) {
	cause := context.Cause(ctx)
	switch {
	case cause == nil:
		return "", "", false
	case errors.Is(cause, errEndReached):
		return model.StatusDone, "", true
	case errors.Is(cause, errCancelled):
		return model.StatusCancelled, "cancelled by user", true
	default:
		return model.StatusFailed, "interrupted: " + cause.Error(), true
	}
}

// outputPath builds <Dir>/20261126-2100_<channel>_<title>.ts, avoiding collisions.
func (s *Service) outputPath(r model.Reservation, channel string) (string, error) {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", err
	}
	base := fmt.Sprintf("%s_%s_%s", r.Start.Format("20060102-1504"), sanitize(channel, 40), sanitize(r.Title, 120))
	p := filepath.Join(s.Dir, base+".ts")
	for i := 2; ; i++ {
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return p, nil
		}
		p = filepath.Join(s.Dir, fmt.Sprintf("%s-%d.ts", base, i))
	}
}

// sanitize makes s safe as part of a file name and cuts it to maxBytes.
func sanitize(s string, maxBytes int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r < 0x20 || r == 0x7f:
			return '_'
		case r == '　':
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	for len(s) > maxBytes {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	if s == "" || s == "." || s == ".." {
		return "_"
	}
	return s
}

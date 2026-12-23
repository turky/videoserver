package recorder

import (
	"context"
	"errors"
	"time"

	"videoserver/internal/db"
	"videoserver/internal/model"
)

// Run starts recordings on time until ctx is done, then stops the running
// recordings (recpt1 gets SIGTERM) and waits for them.
func (s *Service) Run(ctx context.Context) error {
	s.init()
	if err := s.recover(ctx); err != nil {
		return err
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			s.Log.Info("scheduler stopping, waiting for recordings")
			s.wg.Wait()
			return nil
		case <-timer.C:
		case <-s.wake:
		}
		next, err := s.tick(ctx)
		if err != nil && ctx.Err() == nil {
			s.Log.Error("scheduler tick", "err", err)
		}
		// 取り消し・失敗した予約があれば、その再放送をキーワード録画で予約する
		if s.rulesPending.Swap(false) && ctx.Err() == nil {
			if res, err := s.ApplyRules(ctx); err != nil {
				s.Log.Error("keyword rules", "err", err)
			} else if res.Added > 0 || res.Removed > 0 {
				s.Log.Info("keyword rules applied", "added", res.Added, "removed", res.Removed)
			}
		}
		timer.Reset(min(time.Until(next), s.Poll))
	}
}

// recover fixes state left by a previous process that died mid-recording:
// the old recording is marked failed, and a reservation that has not ended
// yet goes back to scheduled so that recording resumes into a new file.
func (s *Service) recover(ctx context.Context) error {
	if err := s.DB.FailStaleRecordings(ctx); err != nil {
		return err
	}
	stale, err := s.DB.ListReservations(ctx, db.ReservationFilter{Statuses: []model.ReservationStatus{model.StatusRecording}})
	if err != nil {
		return err
	}
	now := s.Now()
	for _, r := range stale {
		to, note := model.StatusFailed, "interrupted: server restarted"
		if r.End.After(now) {
			to, note = model.StatusScheduled, "resumed after server restart"
		}
		s.Log.Warn("recording interrupted by restart", "id", r.ID, "title", r.Title, "now", to)
		if _, err := s.DB.SetReservationStatus(ctx, r.ID, to, note, model.StatusRecording); err != nil {
			return err
		}
		if to == model.StatusFailed {
			s.rulesStale()
		}
	}
	return nil
}

// tick starts due reservations, applies changes made by other processes
// to running ones, and returns when it wants to run next.
func (s *Service) tick(ctx context.Context) (time.Time, error) {
	now := s.Now()
	scheduled, err := s.DB.ListReservations(ctx, db.ReservationFilter{
		Statuses: []model.ReservationStatus{model.StatusScheduled},
	})
	if err != nil {
		return now.Add(s.Poll), err
	}
	next := now.Add(s.Poll)
	for _, r := range scheduled {
		startAt := r.Start.Add(-s.PreMargin)
		switch {
		case !r.End.After(now):
			s.Log.Warn("reservation missed", "id", r.ID, "title", r.Title)
			s.DB.SetReservationStatus(ctx, r.ID, model.StatusFailed, "missed: server was not running", model.StatusScheduled)
			s.rulesStale()
		case !startAt.After(now):
			s.start(ctx, r)
		case startAt.Before(next):
			next = startAt
		}
	}

	// 別プロセス（CLIの reserve cancel / epg）による変更を録画中の予約に反映する
	s.mu.Lock()
	ids := make([]int64, 0, len(s.active))
	for id := range s.active {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	// 録画中に空き容量が尽きそうなら止める（DB も同じディスクにあると壊れかねない）
	if len(ids) > 0 {
		if err := s.checkFree(s.StopFree); errors.Is(err, errDiskFull) {
			s.Log.Error("disk almost full, stopping recordings", "err", err)
			for _, id := range ids {
				s.stopActive(id, err)
			}
			ids = nil
		}
	}
	for _, id := range ids {
		r, err := s.DB.GetReservation(ctx, id)
		if err != nil {
			continue
		}
		switch r.Status {
		case model.StatusCancelled:
			s.stopActive(id, errCancelled)
		case model.StatusRecording:
			s.updateEnd(id, r.End)
		}
	}
	return next, nil
}

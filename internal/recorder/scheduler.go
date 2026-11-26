package recorder

import (
	"context"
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
		timer.Reset(min(time.Until(next), s.Poll))
	}
}

// recover fixes state left by a previous process that died mid-recording.
func (s *Service) recover(ctx context.Context) error {
	stale, err := s.DB.ListReservations(ctx, db.ReservationFilter{Statuses: []model.ReservationStatus{model.StatusRecording}})
	if err != nil {
		return err
	}
	for _, r := range stale {
		s.Log.Warn("recording interrupted by restart", "id", r.ID, "title", r.Title)
		if _, err := s.DB.SetReservationStatus(ctx, r.ID, model.StatusFailed, "interrupted: server restarted", model.StatusRecording); err != nil {
			return err
		}
	}
	return s.DB.FailStaleRecordings(ctx)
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

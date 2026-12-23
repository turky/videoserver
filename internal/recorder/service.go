// Package recorder reserves programs and records them on time.
package recorder

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/disk"
	"videoserver/internal/model"
	"videoserver/internal/recpt1"
	"videoserver/internal/tuner"
)

type Tuners interface {
	Acquire(ctx context.Context, bt config.BroadcastType, prio tuner.Priority, label string) (*tuner.Lease, error)
	Count(bt config.BroadcastType) int
}

type Recpt1 interface {
	Record(ctx context.Context, o recpt1.Options) error
}

var (
	ErrProgramNotFound = errors.New("program not found")
	ErrProgramEnded    = errors.New("program already ended")
	ErrNoChannel       = errors.New("channel not registered")
	ErrNotActive       = errors.New("reservation is not scheduled or recording")
)

// Service owns reservations: it creates and cancels them, and its Run loop
// starts and stops the recordings.
type Service struct {
	DB         *db.DB
	Tuners     Tuners
	Recpt1     Recpt1
	Log        *slog.Logger
	Dir        string        // 録画ファイルの保存先
	PreMargin  time.Duration // 開始の何秒前から録るか
	PostMargin time.Duration // 終了後に何秒余分に録るか
	Poll       time.Duration // 他プロセス（CLI）による変更を拾う間隔
	Now        func() time.Time
	// MinFree: この空き容量（バイト）を下回っていたら録画を始めない。0 = 確認しない
	MinFree uint64
	// StopFree: 録画中にこの空き容量を下回ったら録画を止める。0 = 確認しない
	StopFree uint64
	// RetryDelay: recpt1 が途中で終わったときに録り直すまでの待ち時間（倍々で最大1分）
	RetryDelay time.Duration
	// DiskStat は空き容量の取得（テスト用に差し替え可能）。nil = disk.Stat
	DiskStat func(dir string) (disk.Usage, error)

	// rulesMu serializes ApplyRules / DeleteRule (EPG updates and API calls).
	rulesMu sync.Mutex
	// rulesPending asks the Run loop to apply keyword rules again: a
	// reservation was cancelled or failed, so its rebroadcast may now be wanted.
	rulesPending atomic.Bool

	mu     sync.Mutex
	active map[int64]*activeRec
	wake   chan struct{}
	wg     sync.WaitGroup
}

func (s *Service) init() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		s.active = map[int64]*activeRec{}
		s.wake = make(chan struct{}, 1)
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.Poll == 0 {
		s.Poll = 30 * time.Second
	}
	if s.RetryDelay == 0 {
		s.RetryDelay = 5 * time.Second
	}
}

func (s *Service) diskStat(dir string) (disk.Usage, error) {
	if s.DiskStat != nil {
		return s.DiskStat(dir)
	}
	return disk.Stat(dir)
}

// Disk reports the free space of the recording directory.
func (s *Service) Disk() (disk.Usage, error) { return s.diskStat(s.Dir) }

// rulesStale makes the Run loop apply keyword rules again.
func (s *Service) rulesStale() {
	s.rulesPending.Store(true)
	s.Notify()
}

// Notify wakes the scheduler loop to re-read reservations.
func (s *Service) Notify() {
	s.init()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Reserve schedules the program. The returned conflicts are other active
// reservations that, together with the new one, need more tuners than
// exist at some moment; the reservation is still created.
func (s *Service) Reserve(ctx context.Context, key model.ProgramKey) (model.Reservation, []model.Reservation, error) {
	s.init()
	p, err := s.DB.GetProgram(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Reservation{}, nil, ErrProgramNotFound
	}
	if err != nil {
		return model.Reservation{}, nil, err
	}
	if !p.End.After(s.Now()) {
		return model.Reservation{}, nil, ErrProgramEnded
	}
	ch, err := s.DB.GetChannelByService(ctx, model.ServiceKey{NetworkID: key.NetworkID, ServiceID: key.ServiceID})
	if errors.Is(err, sql.ErrNoRows) {
		return model.Reservation{}, nil, ErrNoChannel
	}
	if err != nil {
		return model.Reservation{}, nil, err
	}
	r, err := s.DB.CreateReservation(ctx, model.Reservation{
		ProgramKey: key, Type: ch.Type, Title: p.Title, Detail: p.Detail, Start: p.Start, End: p.End,
	})
	if err != nil {
		return r, nil, err
	}
	s.Log.Info("reserved", "id", r.ID, "title", r.Title, "start", r.Start.Format("01/02 15:04"), "channel", ch.Name)
	s.Notify()
	conflicts, err := s.Conflicts(ctx, r)
	return r, conflicts, err
}

// Cancel cancels a scheduled reservation, or stops a running recording
// (the file recorded so far is kept).
func (s *Service) Cancel(ctx context.Context, id int64) error {
	s.init()
	ok, err := s.DB.SetReservationStatus(ctx, id, model.StatusCancelled, "cancelled by user",
		model.StatusScheduled, model.StatusRecording)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotActive
	}
	s.stopActive(id, errCancelled)
	s.rulesStale()
	return nil
}

// Conflicts returns the active reservations overlapping r when, at some
// moment, more reservations of r's tuner type overlap than there are tuners.
func (s *Service) Conflicts(ctx context.Context, r model.Reservation) ([]model.Reservation, error) {
	others, err := s.DB.ListReservations(ctx, db.ReservationFilter{
		Statuses: []model.ReservationStatus{model.StatusScheduled, model.StatusRecording},
		EndAfter: r.Start, Before: r.End,
	})
	if err != nil {
		return nil, err
	}
	var same []model.Reservation
	for _, o := range others {
		if o.ID != r.ID && o.Type == r.Type {
			same = append(same, o)
		}
	}
	if maxOverlap(append(same, r)) <= s.Tuners.Count(r.Type) {
		return nil, nil
	}
	return same, nil
}

// maxOverlap is the largest number of reservations airing at the same instant.
func maxOverlap(rs []model.Reservation) int {
	type ev struct {
		t     time.Time
		delta int
	}
	var evs []ev
	for _, r := range rs {
		evs = append(evs, ev{r.Start, +1}, ev{r.End, -1})
	}
	// at equal times process ends first: back-to-back programs do not overlap
	slices.SortFunc(evs, func(a, b ev) int {
		if c := a.t.Compare(b.t); c != 0 {
			return c
		}
		return a.delta - b.delta
	})
	cur, best := 0, 0
	for _, e := range evs {
		cur += e.delta
		best = max(best, cur)
	}
	return best
}

// ApplyTimeChanges reacts to reservations whose program time changed
// (from db.SyncReservationTimes): running recordings get the new end time.
func (s *Service) ApplyTimeChanges(changed []model.Reservation) {
	s.init()
	for _, r := range changed {
		s.Log.Info("reservation time changed", "id", r.ID, "title", r.Title,
			"start", r.Start.Format("01/02 15:04"), "end", r.End.Format("01/02 15:04"))
		s.updateEnd(r.ID, r.End)
	}
	s.Notify()
}

func (s *Service) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("recorder(active=%d)", len(s.active))
}

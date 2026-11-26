// Package tuner hands out exclusive use of tuner devices.
package tuner

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"videoserver/internal/config"
)

type Priority int

const (
	PriorityEPG    Priority = iota // EPG取得: 録画に取り上げられる
	PriorityRecord                 // 予約録画
)

func (p Priority) String() string {
	if p == PriorityRecord {
		return "record"
	}
	return "epg"
}

// ErrPreempted is the cancel cause of a lease taken over by a recording.
var ErrPreempted = errors.New("tuner: preempted by a higher priority user")

// Lease is exclusive use of one device until Release.
// Its Context is cancelled with ErrPreempted when the device is taken over;
// the holder must stop using the device and call Release.
type Lease struct {
	Device   string
	Priority Priority
	Label    string
	Since    time.Time

	ctx     context.Context
	cancel  context.CancelCauseFunc
	release func()
}

func (l *Lease) Context() context.Context { return l.ctx }

// Release returns the device. Safe to call more than once.
func (l *Lease) Release() { l.release() }

// Manager lends devices with priorities.
//
// A PriorityRecord request that finds no free device preempts a
// PriorityEPG lease on a suitable device and waits for it to be released.
// While a recording is waiting, EPG requests do not take freed devices.
type Manager struct {
	mu            sync.Mutex
	tuners        []config.Tuner
	leases        map[string]*Lease
	changed       chan struct{} // closed and replaced on every release
	recordWaiters int
	now           func() time.Time
}

func NewManager(tuners []config.Tuner) *Manager {
	return &Manager{tuners: tuners, leases: map[string]*Lease{}, changed: make(chan struct{}), now: time.Now}
}

// Acquire blocks until a device receiving bt is available for prio, or ctx is done.
// label describes the user (shown in Status).
func (m *Manager) Acquire(ctx context.Context, bt config.BroadcastType, prio Priority, label string) (*Lease, error) {
	waiting := false
	defer func() {
		if waiting {
			m.mu.Lock()
			m.recordWaiters--
			m.mu.Unlock()
		}
	}()
	for {
		m.mu.Lock()
		var (
			supported bool
			victim    *Lease
		)
		for _, t := range m.tuners {
			if !t.Supports(bt) {
				continue
			}
			supported = true
			cur, busy := m.leases[t.Device]
			if !busy {
				if prio == PriorityEPG && m.recordWaiters > 0 {
					continue // 録画待ちに譲る
				}
				l := m.newLease(ctx, t.Device, prio, label)
				m.mu.Unlock()
				return l, nil
			}
			if prio > cur.Priority && victim == nil && cur.ctx.Err() == nil {
				victim = cur
			}
		}
		if !supported {
			m.mu.Unlock()
			return nil, fmt.Errorf("tuner: no tuner supports %s", bt)
		}
		if prio == PriorityRecord && !waiting {
			waiting = true
			m.recordWaiters++
		}
		if victim != nil {
			victim.cancel(ErrPreempted)
		}
		wait := m.changed
		m.mu.Unlock()

		select {
		case <-wait:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
}

// must hold m.mu
func (m *Manager) newLease(ctx context.Context, dev string, prio Priority, label string) *Lease {
	lctx, cancel := context.WithCancelCause(ctx)
	l := &Lease{Device: dev, Priority: prio, Label: label, Since: m.now(), ctx: lctx, cancel: cancel}
	var once sync.Once
	l.release = func() {
		once.Do(func() {
			cancel(context.Canceled)
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.leases[dev] == l {
				delete(m.leases, dev)
			}
			close(m.changed)
			m.changed = make(chan struct{})
		})
	}
	m.leases[dev] = l
	return l
}

type Status struct {
	Device   string                 `json:"device"`
	Types    []config.BroadcastType `json:"types"`
	Busy     bool                   `json:"busy"`
	Priority string                 `json:"priority,omitempty"`
	Label    string                 `json:"label,omitempty"`
	Since    time.Time              `json:"since,omitzero"`
}

func (m *Manager) Status() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, len(m.tuners))
	for i, t := range m.tuners {
		out[i] = Status{Device: t.Device, Types: t.Types}
		if l, ok := m.leases[t.Device]; ok {
			out[i].Busy, out[i].Priority, out[i].Label, out[i].Since = true, l.Priority.String(), l.Label, l.Since
		}
	}
	return out
}

// Count returns how many tuners can receive bt.
func (m *Manager) Count(bt config.BroadcastType) int {
	n := 0
	for _, t := range m.tuners {
		if t.Supports(bt) {
			n++
		}
	}
	return n
}

package tuner

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"videoserver/internal/config"
)

var testTuners = []config.Tuner{
	{Device: "s0", Types: []config.BroadcastType{config.BS, config.CS}},
	{Device: "s1", Types: []config.BroadcastType{config.BS, config.CS}},
	{Device: "t0", Types: []config.BroadcastType{config.GR}},
}

func acquire(t *testing.T, m *Manager, bt config.BroadcastType, p Priority) *Lease {
	t.Helper()
	// the lease lives as long as the ctx passed to Acquire
	l, err := m.Acquire(t.Context(), bt, p, "test")
	if err != nil {
		t.Fatalf("acquire %s/%s: %v", bt, p, err)
	}
	return l
}

func TestAcquireByTypeAndRelease(t *testing.T) {
	m := NewManager(testTuners)
	l := acquire(t, m, config.GR, PriorityRecord)
	if l.Device != "t0" {
		t.Fatalf("device = %s", l.Device)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := m.Acquire(ctx, config.GR, PriorityRecord, "x"); err == nil {
		t.Fatal("expected timeout while the only GR tuner is recording")
	}
	if st := m.Status(); !st[2].Busy || st[2].Priority != "record" || st[0].Busy {
		t.Errorf("status = %+v", st)
	}
	l.Release()
	l.Release()
	if l.Context().Err() == nil {
		t.Error("lease context should be done after release")
	}
	acquire(t, m, config.GR, PriorityEPG)
	if _, err := NewManager(testTuners[:1]).Acquire(context.Background(), config.GR, PriorityEPG, ""); err == nil {
		t.Error("expected error for unsupported type")
	}
	if m.Count(config.BS) != 2 || m.Count(config.GR) != 1 {
		t.Error("count")
	}
}

func TestRecordPreemptsEPG(t *testing.T) {
	m := NewManager(testTuners)
	epg := acquire(t, m, config.GR, PriorityEPG)

	// EPG holder: stops when preempted
	go func() {
		<-epg.Context().Done()
		time.Sleep(10 * time.Millisecond)
		epg.Release()
	}()
	rec := acquire(t, m, config.GR, PriorityRecord)
	if !errors.Is(context.Cause(epg.Context()), ErrPreempted) {
		t.Errorf("epg cause = %v", context.Cause(epg.Context()))
	}
	if rec.Device != "t0" {
		t.Errorf("record device = %s", rec.Device)
	}
}

func TestRecordDoesNotPreemptRecord(t *testing.T) {
	m := NewManager(testTuners)
	r1 := acquire(t, m, config.GR, PriorityRecord)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := m.Acquire(ctx, config.GR, PriorityRecord, "r2"); err == nil {
		t.Fatal("second recording should wait")
	}
	if r1.Context().Err() != nil {
		t.Error("recording lease must not be cancelled")
	}
}

func TestWaitingRecordBeatsEPG(t *testing.T) {
	m := NewManager(testTuners)
	r1 := acquire(t, m, config.GR, PriorityRecord)

	got := make(chan Priority, 2)
	var wg sync.WaitGroup
	wg.Go(func() {
		l, err := m.Acquire(context.Background(), config.GR, PriorityRecord, "r2")
		if err == nil {
			got <- l.Priority
			l.Release()
		}
	})
	time.Sleep(20 * time.Millisecond) // r2 is waiting
	wg.Go(func() {
		l, err := m.Acquire(context.Background(), config.GR, PriorityEPG, "epg")
		if err == nil {
			got <- l.Priority
			l.Release()
		}
	})
	time.Sleep(20 * time.Millisecond)
	r1.Release()
	wg.Wait()
	if first := <-got; first != PriorityRecord {
		t.Errorf("first after release = %s, want record", first)
	}
}

func TestNeverSharesDevice(t *testing.T) {
	m := NewManager(testTuners)
	var inUse [2]atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			p := Priority(i % 2)
			for {
				l, err := m.Acquire(context.Background(), config.BS, p, "")
				if err != nil {
					t.Error(err)
					return
				}
				idx := map[string]int{"s0": 0, "s1": 1}[l.Device]
				if inUse[idx].Add(1) != 1 {
					t.Errorf("device %s shared", l.Device)
				}
				time.Sleep(time.Millisecond)
				inUse[idx].Add(-1)
				preempted := l.Context().Err() != nil
				l.Release()
				if !preempted || p == PriorityRecord {
					return
				}
				// preempted EPG retries
			}
		})
	}
	wg.Wait()
}

package tuner

import (
	"context"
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

func TestAcquireByType(t *testing.T) {
	p := NewPool(testTuners)
	ctx := context.Background()
	d, rel, err := p.Acquire(ctx, config.GR)
	if err != nil || d != "t0" {
		t.Fatalf("GR -> %q %v", d, err)
	}
	// GR tuner busy: next GR acquire waits until release
	ctx2, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, _, err := p.Acquire(ctx2, config.GR); err == nil {
		t.Fatal("expected timeout while GR tuner busy")
	}
	rel()
	rel() // double release is harmless
	if d, _, err := p.Acquire(ctx, config.GR); err != nil || d != "t0" {
		t.Fatalf("after release -> %q %v", d, err)
	}
	if _, _, err := (NewPool(testTuners[:1])).Acquire(ctx, config.GR); err == nil {
		t.Error("expected error for unsupported type")
	}
}

func TestAcquireNeverSharesDevice(t *testing.T) {
	p := NewPool(testTuners)
	var inUse [2]atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			d, rel, err := p.Acquire(context.Background(), config.BS)
			if err != nil {
				t.Error(err)
				return
			}
			i := map[string]int{"s0": 0, "s1": 1}[d]
			if inUse[i].Add(1) != 1 {
				t.Errorf("device %s shared", d)
			}
			time.Sleep(time.Millisecond)
			inUse[i].Add(-1)
			rel()
		})
	}
	wg.Wait()
}

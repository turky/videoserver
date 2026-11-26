// Package tuner hands out exclusive use of tuner devices.
package tuner

import (
	"context"
	"fmt"
	"sync"

	"videoserver/internal/config"
)

// Pool lends devices exclusively. Acquire blocks until a device that can
// receive the requested broadcast type is free or ctx is done.
//
// (手順3でここに優先度と「EPG取得からの取り上げ」を足す)
type Pool struct {
	mu      sync.Mutex
	tuners  []config.Tuner
	busy    map[string]bool
	changed chan struct{} // closed and replaced whenever a device is released
}

func NewPool(tuners []config.Tuner) *Pool {
	return &Pool{tuners: tuners, busy: map[string]bool{}, changed: make(chan struct{})}
}

// Acquire returns a free device for bt and a release func (safe to call once).
func (p *Pool) Acquire(ctx context.Context, bt config.BroadcastType) (string, func(), error) {
	for {
		p.mu.Lock()
		supported := false
		for _, t := range p.tuners {
			if !t.Supports(bt) {
				continue
			}
			supported = true
			if !p.busy[t.Device] {
				p.busy[t.Device] = true
				p.mu.Unlock()
				return t.Device, p.releaseFunc(t.Device), nil
			}
		}
		wait := p.changed
		p.mu.Unlock()
		if !supported {
			return "", nil, fmt.Errorf("tuner: no tuner supports %s", bt)
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return "", nil, ctx.Err()
		}
	}
}

func (p *Pool) releaseFunc(dev string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			delete(p.busy, dev)
			close(p.changed)
			p.changed = make(chan struct{})
		})
	}
}

// Package scan discovers receivable channels by short test recordings.
package scan

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/epgdump"
	"videoserver/internal/model"
	"videoserver/internal/recpt1"
)

type Scanner struct {
	Cfg     config.Config
	Recpt1  recpt1.Runner
	Epgdump epgdump.Runner
	Log     *slog.Logger
	// IncludeAll keeps one-seg / data / radio services that are filtered out by default.
	IncludeAll bool
}

// ScanGR tries every UHF channel in the configured range, in parallel over
// all GR tuners, and returns the TV services found.
func (s *Scanner) ScanGR(ctx context.Context) ([]model.Channel, error) {
	var chans []string
	for ch := s.Cfg.Scan.GRChannelFrom; ch <= s.Cfg.Scan.GRChannelTo; ch++ {
		chans = append(chans, strconv.Itoa(ch))
	}
	results, err := s.probeAll(ctx, config.GR, chans, time.Duration(s.Cfg.Scan.GRSeconds)*time.Second)
	var found []model.Channel
	for _, r := range results {
		for _, c := range r.services {
			if !s.IncludeAll && !isGRTV(c.ServiceID) {
				s.Log.Info("skip non-TV service", "channel", r.channel, "sid", c.ServiceID, "name", c.Name)
				continue
			}
			found = append(found, toModel(config.GR, r.channel, c))
		}
	}
	return dedupe(s.Log, found), err
}

// ScanBS records each configured BS transponder briefly and merges the results.
//
// Every BS TS carries the EIT of all BS services (with the TP/slot that
// broadcasts them), but epgdump only lists services whose EIT appeared in
// the capture, so a single short capture misses some services at random.
// The union of several captures is reliable.
func (s *Scanner) ScanBS(ctx context.Context) ([]model.Channel, error) {
	results, err := s.probeAll(ctx, config.BS, s.Cfg.Scan.BSChannels, time.Duration(s.Cfg.Scan.BSSeconds)*time.Second)
	var found []model.Channel
	skipped := map[int]bool{}
	for _, r := range results {
		for _, c := range r.services {
			ch := c.Recpt1Channel()
			if ch == "" {
				s.Log.Warn("BS service without satellite info", "sid", c.ServiceID, "name", c.Name)
				continue
			}
			if !s.IncludeAll && !isBSTV(c.ServiceID) {
				if !skipped[c.ServiceID] {
					s.Log.Info("skip non-TV service", "channel", ch, "sid", c.ServiceID, "name", c.Name)
					skipped[c.ServiceID] = true
				}
				continue
			}
			found = append(found, toModel(config.BS, ch, c))
		}
	}
	return dedupe(s.Log, found), err
}

func toModel(bt config.BroadcastType, channel string, c epgdump.Channel) model.Channel {
	return model.Channel{
		Type: bt, Channel: channel,
		NetworkID: c.NetworkID, TransportStreamID: c.TransportStreamID,
		ServiceID: c.ServiceID, Name: c.Name,
	}
}

type probeResult struct {
	channel  string
	services []epgdump.Channel
}

// probeAll probes channels in parallel, one worker per tuner of type bt.
// Channels without signal are skipped; other failures are joined into err
// while the successful results are still returned.
func (s *Scanner) probeAll(ctx context.Context, bt config.BroadcastType, channels []string, dur time.Duration) ([]probeResult, error) {
	tuners := s.Cfg.TunersFor(bt)
	if len(tuners) == 0 {
		return nil, fmt.Errorf("scan: no %s tuner configured", bt)
	}
	queue := make(chan string)
	go func() {
		defer close(queue)
		for _, ch := range channels {
			select {
			case queue <- ch:
			case <-ctx.Done():
				return
			}
		}
	}()

	var (
		mu      sync.Mutex
		results []probeResult
		errs    []error
		wg      sync.WaitGroup
	)
	for _, t := range tuners {
		wg.Go(func() {
			for ch := range queue {
				svcs, err := s.probe(ctx, t.Device, ch, dur)
				mu.Lock()
				switch {
				case errors.Is(err, recpt1.ErrCannotTune):
					s.Log.Info("no signal", "channel", ch)
				case err != nil:
					s.Log.Warn("probe failed", "channel", ch, "err", err)
					errs = append(errs, fmt.Errorf("ch %s: %w", ch, err))
				default:
					s.Log.Info("received", "channel", ch, "services", len(svcs))
					results = append(results, probeResult{ch, svcs})
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, errors.Join(errs...)
}

// probe records dur seconds of channel on device and returns the services in it.
func (s *Scanner) probe(ctx context.Context, device, channel string, dur time.Duration) ([]epgdump.Channel, error) {
	if err := os.MkdirAll(s.Cfg.Paths.TmpDir, 0o755); err != nil {
		return nil, err
	}
	ts := filepath.Join(s.Cfg.Paths.TmpDir, fmt.Sprintf("scan-%s.ts", channel))
	defer os.Remove(ts)
	s.Log.Debug("probe", "device", device, "channel", channel)
	err := s.Recpt1.Record(ctx, recpt1.Options{Device: device, Channel: channel, Duration: dur, Output: ts})
	if err != nil {
		return nil, err
	}
	return s.Epgdump.Dump(ctx, ts)
}

// isGRTV reports whether an ISDB-T service_id is a regular TV service.
// service_id = 地域種別(2bit) | 県複フラグ(1) | 事業者識別(4) | service type(2) | number(7);
// type 0 = TV, 1 = data, 3 = partial reception (one-seg).
// e.g. 1024/1032/1048 (NHK/Eテレ/TBS) = TV, 1408 (0x580) = one-seg.
func isGRTV(sid int) bool { return (sid>>7)&0x3 == 0 }

// isBSTV: BS TV services use 101-399; 400-699 radio, 700+ data.
func isBSTV(sid int) bool { return sid < 400 }

// dedupe merges duplicate services. GR services received on several
// physical channels (relay stations) keep the first channel.
func dedupe(log *slog.Logger, chs []model.Channel) []model.Channel {
	SortChannels(chs)
	seen := map[model.ServiceKey]model.Channel{}
	out := chs[:0]
	for _, c := range chs {
		if prev, ok := seen[c.Key()]; ok {
			if prev.Channel == c.Channel {
				continue
			}
			log.Warn("duplicate service, keeping first", "sid", c.ServiceID, "name", c.Name,
				"kept", prev.Channel, "dropped", c.Channel)
			continue
		}
		seen[c.Key()] = c
		out = append(out, c)
	}
	return out
}

// SortChannels orders by type (GR, BS, CS); GR by physical channel then
// service id, BS/CS by service id (= the familiar channel number).
func SortChannels(chs []model.Channel) {
	order := map[config.BroadcastType]int{config.GR: 0, config.BS: 1, config.CS: 2}
	slices.SortStableFunc(chs, func(a, b model.Channel) int {
		if c := cmp.Compare(order[a.Type], order[b.Type]); c != 0 {
			return c
		}
		if a.Type == config.GR {
			return cmp.Or(compareChannel(a.Channel, b.Channel), cmp.Compare(a.ServiceID, b.ServiceID))
		}
		return cmp.Compare(a.ServiceID, b.ServiceID)
	})
}

func compareChannel(a, b string) int {
	ai, aerr := strconv.Atoi(a)
	bi, berr := strconv.Atoi(b)
	if aerr == nil && berr == nil {
		return cmp.Compare(ai, bi)
	}
	return cmp.Compare(a, b)
}

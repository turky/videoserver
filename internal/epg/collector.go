// Package epg collects program guide data from short TS captures.
package epg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/epgdump"
	"videoserver/internal/model"
	"videoserver/internal/recpt1"
	"videoserver/internal/tuner"
)

// Tuners lends tuner devices (implemented by tuner.Manager).
type Tuners interface {
	Acquire(ctx context.Context, bt config.BroadcastType, prio tuner.Priority, label string) (*tuner.Lease, error)
}

type Recorder interface {
	Record(ctx context.Context, o recpt1.Options) error
}

type Dumper interface {
	Dump(ctx context.Context, tsPath string) ([]epgdump.Channel, error)
}

type Collector struct {
	Cfg     config.Config
	DB      *db.DB
	Tuners  Tuners
	Recpt1  Recorder
	Epgdump Dumper
	Log     *slog.Logger
	Now     func() time.Time
}

// Result summarizes one Run.
type Result struct {
	Captures    int
	Failed      []string // channels whose capture failed
	Stats       db.UpsertStats
	NewChannels []model.Channel
	Pruned      int
	Elapsed     time.Duration
}

func (r Result) String() string {
	return fmt.Sprintf("captures=%d failed=%d inserted=%d updated=%d removed=%d time_changed=%d new_channels=%d pruned=%d elapsed=%s",
		r.Captures, len(r.Failed), r.Stats.Inserted, r.Stats.Updated, r.Stats.Removed,
		len(r.Stats.TimeChanged), len(r.NewChannels), r.Pruned, r.Elapsed.Round(time.Second))
}

type capture struct {
	bt      config.BroadcastType
	channel string
	dur     time.Duration
}

// Run captures every channel of the given types (all when empty), stores
// the programs, and records the run in epg_jobs.
func (c *Collector) Run(ctx context.Context, types ...config.BroadcastType) (Result, error) {
	return c.job(ctx, types, nil)
}

// Retry captures only the given channels (Result.Failed of an earlier run).
func (c *Collector) Retry(ctx context.Context, channels []string) (Result, error) {
	return c.job(ctx, nil, channels)
}

func (c *Collector) job(ctx context.Context, types []config.BroadcastType, only []string) (Result, error) {
	if len(types) == 0 {
		types = []config.BroadcastType{config.GR, config.BS}
	}
	now := c.now()
	jobID, err := c.DB.StartEpgJob(ctx, now)
	if err != nil {
		return Result{}, err
	}
	res, runErr := c.run(ctx, now, types, only)
	res.Elapsed = c.now().Sub(now)

	status := "done"
	detail := res.String()
	if runErr != nil {
		// 一部の局だけ失敗した場合は "partial"（翌日の取得まで待てばよい）
		status = "failed"
		// 再試行（only）は一部の局だけなので、失敗しても全体としては partial
		if len(res.Failed) > 0 && (res.Captures > 0 || only != nil) {
			status = "partial"
		}
		detail += "\n" + runErr.Error()
	}
	// ctx may be cancelled; still record the outcome.
	if err := c.DB.FinishEpgJob(context.WithoutCancel(ctx), jobID, status, detail); err != nil {
		c.Log.Error("finish epg job", "err", err)
	}
	return res, runErr
}

func (c *Collector) run(ctx context.Context, seenAt time.Time, types []config.BroadcastType, only []string) (Result, error) {
	caps, err := c.plan(ctx, types)
	if err != nil {
		return Result{}, err
	}
	if only != nil {
		caps = slices.DeleteFunc(caps, func(cp capture) bool { return !slices.Contains(only, cp.channel) })
		if len(caps) == 0 {
			return Result{}, errors.New("epg: none of the channels to retry is enabled")
		}
	}
	if err := os.MkdirAll(c.Cfg.Paths.TmpDir, 0o755); err != nil {
		return Result{}, err
	}

	var (
		mu   sync.Mutex
		res  Result
		errs []error
		wg   sync.WaitGroup
	)
	for _, cp := range caps {
		wg.Go(func() {
			st, added, err := c.collectWithRetry(ctx, cp, seenAt)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if ctx.Err() == nil {
					c.Log.Warn("epg capture failed", "channel", cp.channel, "err", err)
				}
				res.Failed = append(res.Failed, cp.channel)
				errs = append(errs, fmt.Errorf("%s: %w", cp.channel, err))
				return
			}
			res.Captures++
			res.Stats.Add(st)
			res.NewChannels = append(res.NewChannels, added...)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return res, err
	}

	retention := time.Duration(c.Cfg.EPG.RetentionHours) * time.Hour
	if res.Pruned, err = c.DB.PrunePrograms(ctx, c.now().Add(-retention)); err != nil {
		errs = append(errs, err)
	}
	slices.Sort(res.Failed)
	return res, errors.Join(errs...)
}

// plan lists the captures: each GR physical channel that has an enabled
// service, plus the configured BS transport streams.
func (c *Collector) plan(ctx context.Context, types []config.BroadcastType) ([]capture, error) {
	var caps []capture
	for _, bt := range types {
		switch bt {
		case config.GR:
			chs, err := c.DB.ListChannels(ctx, config.GR, true)
			if err != nil {
				return nil, err
			}
			seen := map[string]bool{}
			for _, ch := range chs {
				if !seen[ch.Channel] {
					seen[ch.Channel] = true
					caps = append(caps, capture{config.GR, ch.Channel, time.Duration(c.Cfg.EPG.GRSeconds) * time.Second})
				}
			}
		case config.BS:
			for _, ch := range c.Cfg.EPG.BSChannels {
				caps = append(caps, capture{config.BS, ch, time.Duration(c.Cfg.EPG.BSSeconds) * time.Second})
			}
		default:
			return nil, fmt.Errorf("epg: %s not supported yet", bt)
		}
	}
	if len(caps) == 0 {
		return nil, errors.New("epg: nothing to collect (run `videoserver scan` first)")
	}
	return caps, nil
}

// maxPreemptRetries is how often a capture taken over by a recording is
// retried (it waits for the next free tuner).
const maxPreemptRetries = 3

func (c *Collector) collectWithRetry(ctx context.Context, cp capture, seenAt time.Time) (db.UpsertStats, []model.Channel, error) {
	for i := 0; ; i++ {
		st, added, err := c.collectOne(ctx, cp, seenAt)
		if !errors.Is(err, tuner.ErrPreempted) || i >= maxPreemptRetries || ctx.Err() != nil {
			return st, added, err
		}
		c.Log.Info("epg capture preempted by a recording, will retry", "channel", cp.channel, "attempt", i+1)
	}
}

func (c *Collector) collectOne(ctx context.Context, cp capture, seenAt time.Time) (db.UpsertStats, []model.Channel, error) {
	lease, err := c.Tuners.Acquire(ctx, cp.bt, tuner.PriorityEPG, "EPG "+cp.channel)
	if err != nil {
		return db.UpsertStats{}, nil, err
	}
	ts := filepath.Join(c.Cfg.Paths.TmpDir, "epg-"+cp.channel+".ts")
	defer os.Remove(ts)
	c.Log.Info("epg capture", "channel", cp.channel, "device", lease.Device, "seconds", cp.dur.Seconds())
	// lease.Context() is cancelled when a recording takes the tuner over
	err = c.Recpt1.Record(lease.Context(), recpt1.Options{Device: lease.Device, Channel: cp.channel, Duration: cp.dur, Output: ts})
	lease.Release() // epgdump does not need the tuner
	if err != nil {
		return db.UpsertStats{}, nil, err
	}

	svcs, err := c.Epgdump.Dump(ctx, ts)
	if err != nil {
		return db.UpsertStats{}, nil, err
	}
	var (
		progs []model.Program
		chans []model.Channel
	)
	for _, s := range svcs {
		if !model.IsTVService(cp.bt, s.ServiceID) {
			continue
		}
		recCh := cp.channel
		if cp.bt != config.GR {
			if recCh = s.Recpt1Channel(); recCh == "" {
				continue
			}
		}
		chans = append(chans, model.Channel{
			Type: cp.bt, Channel: recCh, NetworkID: s.NetworkID, TransportStreamID: s.TransportStreamID,
			ServiceID: s.ServiceID, Name: s.Name,
		})
		for _, p := range s.Programs {
			if mp, ok := convert(s, p); ok {
				progs = append(progs, mp)
			}
		}
	}

	// 番組表から見つかった新しい局（地デジのサブチャンネル等）を自動登録する
	added, err := c.addNewChannels(ctx, chans)
	if err != nil {
		return db.UpsertStats{}, nil, err
	}
	st, err := c.DB.UpsertPrograms(ctx, progs, seenAt)
	c.Log.Info("epg stored", "channel", cp.channel, "services", len(chans), "programs", len(progs),
		"inserted", st.Inserted, "updated", st.Updated, "removed", st.Removed)
	return st, added, err
}

// addNewChannels registers services not yet in the DB. Existing rows are
// left untouched so a capture cannot overwrite what scan decided
// (e.g. which physical channel to use for a relay station).
func (c *Collector) addNewChannels(ctx context.Context, chans []model.Channel) ([]model.Channel, error) {
	existing, err := c.DB.ListChannels(ctx, "", false)
	if err != nil {
		return nil, err
	}
	known := map[model.ServiceKey]bool{}
	for _, e := range existing {
		known[e.Key()] = true
	}
	var fresh []model.Channel
	for _, ch := range chans {
		if !known[ch.Key()] {
			known[ch.Key()] = true
			fresh = append(fresh, ch)
		}
	}
	if len(fresh) == 0 {
		return nil, nil
	}
	added, err := c.DB.UpsertChannels(ctx, fresh)
	for _, a := range added {
		c.Log.Info("new channel from epg", "type", a.Type, "channel", a.Channel, "sid", a.ServiceID, "name", a.Name)
	}
	return added, err
}

func convert(s epgdump.Channel, p epgdump.Program) (model.Program, bool) {
	if p.EndMs <= p.StartMs || p.Title == "" {
		return model.Program{}, false // 時間未定などは扱わない
	}
	mp := model.Program{
		ProgramKey: model.ProgramKey{NetworkID: s.NetworkID, ServiceID: s.ServiceID, EventID: p.EventID},
		Start:      p.Start(),
		End:        p.End(),
		Title:      p.Title,
		Detail:     p.Detail,
		FreeCA:     p.FreeCA,
	}
	for _, e := range p.ExtDetail {
		mp.Extended = append(mp.Extended, model.ExtItem{Description: e.Description, Item: e.Item})
	}
	for _, cat := range p.Category {
		mp.Categories = append(mp.Categories, model.Category{Large: cat.Large.Ja, Middle: cat.Middle.Ja})
	}
	if len(mp.Categories) > 0 {
		mp.Genre = mp.Categories[0].Large
	}
	if p.Video != nil {
		mp.Video = strings.TrimSpace(p.Video.Resolution + " " + p.Video.Aspect)
	}
	return mp, true
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

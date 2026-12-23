package recorder

import (
	"context"
	"errors"
	"time"

	"videoserver/internal/db"
	"videoserver/internal/model"
	"videoserver/internal/search"
)

// RuleLookahead is how far ahead keyword rules look for programs
// (the EPG holds about 8 days).
const RuleLookahead = 8 * 24 * time.Hour

// RuleResult summarizes one ApplyRules run.
type RuleResult struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
}

// ApplyRules brings the reservations of keyword rules up to date with the
// current EPG:
//
//   - every upcoming program matching an enabled rule is reserved, unless
//     the program already has a reservation in any status (a manual one, a
//     finished recording, or one the user cancelled: it is not reserved again);
//   - a rule's reservation that has not started yet is removed when no
//     enabled rule matches its program any more (the rule was changed or
//     disabled, the program changed, or its channel was disabled).
//
// It runs after every EPG update and whenever a rule changes.
func (s *Service) ApplyRules(ctx context.Context) (RuleResult, error) {
	s.init()
	s.rulesMu.Lock()
	defer s.rulesMu.Unlock()
	var res RuleResult

	rules, err := s.DB.ListRules(ctx)
	if err != nil {
		return res, err
	}
	chs, err := s.DB.ListChannels(ctx, "", true)
	if err != nil {
		return res, err
	}
	byKey := map[model.ServiceKey]model.Channel{}
	keys := make([]model.ServiceKey, len(chs))
	for i, c := range chs {
		keys[i] = c.Key()
		byKey[c.Key()] = c
	}
	now := s.Now()
	var ps []model.Program
	if len(keys) > 0 {
		if ps, err = s.DB.ListPrograms(ctx, db.ProgramFilter{From: now, To: now.Add(RuleLookahead), Services: keys}); err != nil {
			return res, err
		}
	}

	// 番組ごとに、最初に合ったルール
	type want struct {
		p    model.Program
		rule model.KeywordRule
	}
	wanted := map[model.ProgramKey]bool{}
	var order []want
	for _, k := range rules {
		cond := search.RuleCondition(k)
		if !k.Enabled || !cond.Specific() {
			continue
		}
		for _, p := range ps {
			ch := byKey[model.ServiceKey{NetworkID: p.NetworkID, ServiceID: p.ServiceID}]
			if wanted[p.ProgramKey] || !p.End.After(now) || (k.Type != "" && ch.Type != k.Type) || !cond.Match(p) {
				continue
			}
			wanted[p.ProgramKey] = true
			order = append(order, want{p, k})
		}
	}

	// 合わなくなった予約を取り下げる（始まる前のものだけ）
	scheduled, err := s.DB.ListReservations(ctx, db.ReservationFilter{Statuses: []model.ReservationStatus{model.StatusScheduled}})
	if err != nil {
		return res, err
	}
	for _, r := range scheduled {
		if r.RuleID == 0 || wanted[r.ProgramKey] || !r.Start.Add(-s.PreMargin).After(now) ||
			!r.Start.Before(now.Add(RuleLookahead)) {
			continue
		}
		ok, err := s.DB.DeleteUnstartedReservation(ctx, r.ID)
		if err != nil {
			return res, err
		}
		if ok {
			res.Removed++
			s.Log.Info("keyword reservation withdrawn", "id", r.ID, "rule", r.RuleID, "title", r.Title,
				"start", r.Start.Format("01/02 15:04"))
		}
	}

	reserved, err := s.DB.ReservedEvents(ctx, now)
	if err != nil {
		return res, err
	}
	for _, w := range order {
		if reserved[w.p.ProgramKey] {
			continue
		}
		ch := byKey[model.ServiceKey{NetworkID: w.p.NetworkID, ServiceID: w.p.ServiceID}]
		r, err := s.DB.CreateReservation(ctx, model.Reservation{
			ProgramKey: w.p.ProgramKey, Type: ch.Type, Title: w.p.Title, Start: w.p.Start, End: w.p.End, RuleID: w.rule.ID,
		})
		if errors.Is(err, db.ErrAlreadyReserved) {
			continue // 別のプロセス（CLI）が同時に予約した
		}
		if err != nil {
			return res, err
		}
		res.Added++
		s.Log.Info("keyword reserved", "id", r.ID, "rule", w.rule.Name, "title", r.Title,
			"start", r.Start.Format("01/02 15:04"), "channel", ch.Name)
	}
	if res.Added > 0 || res.Removed > 0 {
		s.Notify()
	}
	return res, nil
}

// DeleteRule removes a keyword rule and withdraws its reservations that
// have not started yet. Running and finished ones are kept.
func (s *Service) DeleteRule(ctx context.Context, id int64) (RuleResult, error) {
	s.init()
	s.rulesMu.Lock()
	defer s.rulesMu.Unlock()
	var res RuleResult
	if _, err := s.DB.GetRule(ctx, id); err != nil {
		return res, err
	}
	scheduled, err := s.DB.ListReservations(ctx, db.ReservationFilter{Statuses: []model.ReservationStatus{model.StatusScheduled}})
	if err != nil {
		return res, err
	}
	now := s.Now()
	for _, r := range scheduled {
		if r.RuleID != id || !r.Start.Add(-s.PreMargin).After(now) {
			continue
		}
		ok, err := s.DB.DeleteUnstartedReservation(ctx, r.ID)
		if err != nil {
			return res, err
		}
		if ok {
			res.Removed++
		}
	}
	if err := s.DB.DeleteRule(ctx, id); err != nil {
		return res, err
	}
	s.Log.Info("keyword rule deleted", "id", id, "withdrawn", res.Removed)
	if res.Removed > 0 {
		s.Notify()
	}
	return res, nil
}

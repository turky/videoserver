package recorder

import (
	"context"
	"errors"
	"slices"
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
	// Skipped counts matching programs not reserved because the same
	// episode airs earlier or was already recorded (rules with SkipDuplicates).
	Skipped int `json:"skipped"`
}

// countsAsHad reports whether a reservation in this status means the
// episode is (or will be) recorded. Cancelled and failed ones do not:
// their rebroadcast may be reserved.
func countsAsHad(s model.ReservationStatus) bool {
	return s == model.StatusScheduled || s == model.StatusRecording || s == model.StatusDone
}

type airing struct {
	ep    search.Episode
	key   model.ProgramKey
	start time.Time
}

// episodes indexes airings by title for the rebroadcast check.
type episodes map[string][]airing

func (e *episodes) add(ep search.Episode, key model.ProgramKey, start time.Time) {
	if *e == nil {
		*e = episodes{}
	}
	(*e)[ep.Title] = append((*e)[ep.Title], airing{ep, key, start})
}

// has reports whether another airing of the same episode starts no later than start.
func (e episodes) has(ep search.Episode, key model.ProgramKey, start time.Time) bool {
	for _, a := range e[ep.Title] {
		if a.key != key && !a.start.After(start) && a.ep.Same(ep) {
			return true
		}
	}
	return false
}

// ApplyRules brings the reservations of keyword rules up to date with the
// current EPG:
//
//   - every upcoming program matching an enabled rule is reserved, unless
//     the program already has a reservation in any status (a manual one, a
//     finished recording, or one the user cancelled: it is not reserved again);
//   - with SkipDuplicates, a program is not reserved when the same episode
//     (search.Episode) has an earlier reservation or recording, or airs
//     earlier within the lookahead: only the first airing is recorded;
//   - a rule's reservation that has not started yet is removed when no
//     enabled rule wants its program any more (the rule was changed or
//     disabled, the program changed, its channel was disabled, or it
//     became a rebroadcast of an earlier airing).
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
	matched := map[model.ProgramKey]bool{}
	var order []want
	for _, k := range rules {
		cond := search.RuleCondition(k)
		if !k.Enabled || !cond.Specific() {
			continue
		}
		for _, p := range ps {
			ch := byKey[model.ServiceKey{NetworkID: p.NetworkID, ServiceID: p.ServiceID}]
			if matched[p.ProgramKey] || !p.End.After(now) || (k.Type != "" && ch.Type != k.Type) || !cond.Match(p) {
				continue
			}
			matched[p.ProgramKey] = true
			order = append(order, want{p, k})
		}
	}
	// 放送順に見て、同じ回は最初の放送だけを予約する
	slices.SortStableFunc(order, func(a, b want) int { return a.p.Start.Compare(b.p.Start) })

	all, err := s.DB.ListReservations(ctx, db.ReservationFilter{})
	if err != nil {
		return res, err
	}
	// withdrawable: この実行で取り下げるかもしれない予約（ルールの予約で、まだ始まっていない）
	withdrawable := func(r model.Reservation) bool {
		return r.RuleID != 0 && r.Status == model.StatusScheduled && r.Start.Add(-s.PreMargin).After(now) &&
			r.Start.Before(now.Add(RuleLookahead))
	}
	byEvent := map[model.ProgramKey]model.Reservation{}
	var prior episodes // 予約・録画済みの回（この実行で変わらないもの）
	for _, r := range all {
		if cur, ok := byEvent[r.ProgramKey]; !ok || (!countsAsHad(cur.Status) && countsAsHad(r.Status)) {
			byEvent[r.ProgramKey] = r
		}
		if countsAsHad(r.Status) && !withdrawable(r) {
			prior.add(search.EpisodeOf(r.Title, r.Detail), r.ProgramKey, r.Start)
		}
	}

	wanted := map[model.ProgramKey]bool{}
	var accepted episodes
	var add []want
	for _, w := range order {
		ep := search.EpisodeOf(w.p.Title, w.p.Detail)
		if w.rule.SkipDuplicates && (prior.has(ep, w.p.ProgramKey, w.p.Start) || accepted.has(ep, w.p.ProgramKey, w.p.Start)) {
			res.Skipped++
			continue
		}
		r, exists := byEvent[w.p.ProgramKey]
		if exists && !countsAsHad(r.Status) {
			// 取り消した・失敗した番組はまた予約しない。再放送の判定にも数えない
			continue
		}
		wanted[w.p.ProgramKey] = true
		accepted.add(ep, w.p.ProgramKey, w.p.Start)
		if !exists {
			add = append(add, w)
		}
	}

	// 合わなくなった予約（重複になったものを含む）を取り下げる（始まる前のものだけ）
	for _, r := range all {
		if !withdrawable(r) || wanted[r.ProgramKey] {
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

	for _, w := range add {
		ch := byKey[model.ServiceKey{NetworkID: w.p.NetworkID, ServiceID: w.p.ServiceID}]
		r, err := s.DB.CreateReservation(ctx, model.Reservation{
			ProgramKey: w.p.ProgramKey, Type: ch.Type, Title: w.p.Title, Detail: w.p.Detail,
			Start: w.p.Start, End: w.p.End, RuleID: w.rule.ID,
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

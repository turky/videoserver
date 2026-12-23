package api

import (
	"net/http"
	"slices"
	"strings"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/model"
	"videoserver/internal/recorder"
	"videoserver/internal/search"
)

type ruleView struct {
	model.KeywordRule
	// Reserved is the number of the rule's reservations that are scheduled or recording.
	Reserved int `json:"reserved"`
	// Next is the earliest of them (nil when none).
	Next *reservationView `json:"next"`
}

// listRules: GET /api/rules
func (s *Server) listRules(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rules, err := s.DB.ListRules(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	rs, err := s.DB.ListReservations(ctx, db.ReservationFilter{
		Statuses: []model.ReservationStatus{model.StatusScheduled, model.StatusRecording},
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	names, err := s.channelNames(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]ruleView, len(rules))
	idx := map[int64]int{}
	for i, k := range rules {
		out[i] = ruleView{KeywordRule: k}
		idx[k.ID] = i
	}
	for _, res := range rs { // 開始順
		i, ok := idx[res.RuleID]
		if !ok {
			continue
		}
		out[i].Reserved++
		if out[i].Next == nil {
			v := reservationView{Reservation: res, Conflicts: []model.Reservation{},
				ChannelName: names[model.ServiceKey{NetworkID: res.NetworkID, ServiceID: res.ServiceID}]}
			out[i].Next = &v
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type ruleBody struct {
	Name     string               `json:"name"`
	Keyword  string               `json:"keyword"`
	Tags     []string             `json:"tags"`
	Genre    string               `json:"genre"`
	Type     config.BroadcastType `json:"type"`
	Extended bool                 `json:"extended"`
	Enabled  *bool                `json:"enabled"` // default true
	// SkipDuplicates: avoid rebroadcasts (default true)
	SkipDuplicates *bool `json:"skip_duplicates"`
}

// rule validates the body. It returns a message for a 400 when invalid.
func (b ruleBody) rule() (model.KeywordRule, string) {
	k := model.KeywordRule{
		Name: strings.TrimSpace(b.Name), Keyword: strings.TrimSpace(b.Keyword), Genre: strings.TrimSpace(b.Genre),
		Type: b.Type, Extended: b.Extended, Enabled: b.Enabled == nil || *b.Enabled, Tags: []string{},
		SkipDuplicates: b.SkipDuplicates == nil || *b.SkipDuplicates,
	}
	if k.Type != "" && !k.Type.Valid() {
		return k, "invalid type"
	}
	for _, t := range b.Tags {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(k.Tags, t) {
			if strings.Contains(t, ",") {
				return k, "invalid tag"
			}
			k.Tags = append(k.Tags, t)
		}
	}
	if !search.RuleCondition(k).Specific() {
		return k, "キーワード・タグ・ジャンルのどれかを指定してください"
	}
	if k.Name == "" {
		parts := []string{}
		if k.Keyword != "" {
			parts = append(parts, k.Keyword)
		}
		for _, t := range k.Tags {
			parts = append(parts, "【"+t+"】")
		}
		if k.Genre != "" {
			parts = append(parts, k.Genre)
		}
		k.Name = strings.Join(parts, " ")
	}
	return k, ""
}

type ruleResponse struct {
	Rule   model.KeywordRule   `json:"rule"`
	Result recorder.RuleResult `json:"result"`
}

// createRule: POST /api/rules — stores the rule and reserves its programs now.
func (s *Server) createRule(w http.ResponseWriter, r *http.Request) {
	var b ruleBody
	if !decodeJSON(w, r, &b) {
		return
	}
	k, msg := b.rule()
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	k, err := s.DB.CreateRule(r.Context(), k)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("keyword rule created", "id", k.ID, "name", k.Name)
	s.applyRules(w, r, http.StatusCreated, k)
}

// updateRule: PUT /api/rules/{id} — replaces the rule and re-applies it.
func (s *Server) updateRule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	var b ruleBody
	if !decodeJSON(w, r, &b) {
		return
	}
	k, msg := b.rule()
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	k.ID = id
	k, err := s.DB.UpdateRule(r.Context(), k)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("keyword rule updated", "id", k.ID, "name", k.Name, "enabled", k.Enabled)
	s.applyRules(w, r, http.StatusOK, k)
}

func (s *Server) applyRules(w http.ResponseWriter, r *http.Request, status int, k model.KeywordRule) {
	res, err := s.Rec.ApplyRules(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, status, ruleResponse{Rule: k, Result: res})
}

// deleteRule: DELETE /api/rules/{id} — also withdraws its reservations that have not started.
func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	res, err := s.Rec.DeleteRule(r.Context(), id)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": res})
}

// ruleNames maps rule IDs to names, for the reservation list.
func (s *Server) ruleNames(r *http.Request) (map[int64]string, error) {
	rules, err := s.DB.ListRules(r.Context())
	if err != nil {
		return nil, err
	}
	m := map[int64]string{}
	for _, k := range rules {
		m[k.ID] = k.Name
	}
	return m, nil
}

package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/encoder"
	"videoserver/internal/epg"
	"videoserver/internal/model"
	"videoserver/internal/recorder"
)

// --- channels ---

func (s *Server) listChannels(w http.ResponseWriter, r *http.Request) {
	bt := config.BroadcastType(r.URL.Query().Get("type"))
	if bt != "" && !bt.Valid() {
		writeError(w, http.StatusBadRequest, "invalid type")
		return
	}
	chs, err := s.DB.ListChannels(r.Context(), bt, r.URL.Query().Get("all") == "")
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNil(chs))
}

func (s *Server) patchChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Enabled == nil {
		writeError(w, http.StatusBadRequest, "enabled is required")
		return
	}
	if err := s.DB.SetChannelEnabled(r.Context(), id, *body.Enabled); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) putChannelOrder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "ids is required")
		return
	}
	if err := s.DB.SetChannelOrder(r.Context(), body.IDs); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- programs ---

// reservationRef marks a program in the guide as reserved.
type reservationRef struct {
	ID       int64                   `json:"id"`
	Status   model.ReservationStatus `json:"status"`
	Conflict bool                    `json:"conflict"`
	RuleID   int64                   `json:"rule_id,omitempty"` // キーワード録画による予約
}

type programSummary struct {
	model.ProgramKey
	Start       time.Time       `json:"start"`
	End         time.Time       `json:"end"`
	Title       string          `json:"title"`
	Genre       string          `json:"genre"`
	Reservation *reservationRef `json:"reservation"`
}

type guideChannel struct {
	model.Channel
	Programs []programSummary `json:"programs"`
}

const maxGuideRange = 8 * 24 * time.Hour

// listPrograms returns the guide: enabled channels of a type, each with the
// programs overlapping [from, to). Defaults: from = this hour, to = +24h.
func (s *Server) listPrograms(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	bt := config.BroadcastType(q.Get("type"))
	if bt != "" && !bt.Valid() {
		writeError(w, http.StatusBadRequest, "invalid type")
		return
	}
	from := s.now().Truncate(time.Hour)
	if v := q.Get("from"); v != "" {
		t, err := parseTime(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid from")
			return
		}
		from = t
	}
	to := from.Add(24 * time.Hour)
	if v := q.Get("to"); v != "" {
		t, err := parseTime(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid to")
			return
		}
		to = t
	}
	if !to.After(from) || to.Sub(from) > maxGuideRange {
		writeError(w, http.StatusBadRequest, "range must be positive and at most 8 days")
		return
	}

	ctx := r.Context()
	chs, err := s.DB.ListChannels(ctx, bt, true)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	keys := make([]model.ServiceKey, len(chs))
	for i, c := range chs {
		keys[i] = c.Key()
	}
	var ps []model.Program
	if len(keys) > 0 {
		if ps, err = s.DB.ListPrograms(ctx, db.ProgramFilter{From: from, To: to, Services: keys}); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	refs, err := s.activeReservations(r, from, to)
	if err != nil {
		s.internalError(w, r, err)
		return
	}

	byService := map[model.ServiceKey][]programSummary{}
	for _, p := range ps {
		k := model.ServiceKey{NetworkID: p.NetworkID, ServiceID: p.ServiceID}
		byService[k] = append(byService[k], programSummary{
			ProgramKey: p.ProgramKey, Start: p.Start, End: p.End, Title: p.Title, Genre: p.Genre,
			Reservation: refs[p.ProgramKey],
		})
	}
	out := make([]guideChannel, len(chs))
	for i, c := range chs {
		out[i] = guideChannel{Channel: c, Programs: nonNil(byService[c.Key()])}
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "channels": out})
}

// activeReservations maps program keys to their active reservation within the range.
func (s *Server) activeReservations(r *http.Request, from, to time.Time) (map[model.ProgramKey]*reservationRef, error) {
	rs, err := s.DB.ListReservations(r.Context(), db.ReservationFilter{
		Statuses: []model.ReservationStatus{model.StatusScheduled, model.StatusRecording},
		EndAfter: from, Before: to,
	})
	if err != nil {
		return nil, err
	}
	out := map[model.ProgramKey]*reservationRef{}
	for _, res := range rs {
		conflicts, err := s.Rec.Conflicts(r.Context(), res)
		if err != nil {
			return nil, err
		}
		out[res.ProgramKey] = &reservationRef{ID: res.ID, Status: res.Status, Conflict: len(conflicts) > 0, RuleID: res.RuleID}
	}
	return out, nil
}

func (s *Server) getProgram(w http.ResponseWriter, r *http.Request) {
	nid, ok1 := pathInt(w, r, "nid")
	if !ok1 {
		return
	}
	sid, ok2 := pathInt(w, r, "sid")
	if !ok2 {
		return
	}
	eid, ok3 := pathInt(w, r, "eid")
	if !ok3 {
		return
	}
	ctx := r.Context()
	p, err := s.DB.GetProgram(ctx, model.ProgramKey{NetworkID: int(nid), ServiceID: int(sid), EventID: int(eid)})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	ch, err := s.DB.GetChannelByService(ctx, model.ServiceKey{NetworkID: p.NetworkID, ServiceID: p.ServiceID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.internalError(w, r, err)
		return
	}
	refs, err := s.activeReservations(r, p.Start, p.End)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		model.Program
		Channel     model.Channel   `json:"channel"`
		Reservation *reservationRef `json:"reservation"`
	}{p, ch, refs[p.ProgramKey]})
}

// --- reservations ---

type reservationView struct {
	model.Reservation
	ChannelName string              `json:"channel_name"`
	RuleName    string              `json:"rule_name,omitempty"`
	Conflicts   []model.Reservation `json:"conflicts"`
}

func (s *Server) view(r *http.Request, res model.Reservation, names map[model.ServiceKey]string) (reservationView, error) {
	v := reservationView{Reservation: res, ChannelName: names[model.ServiceKey{NetworkID: res.NetworkID, ServiceID: res.ServiceID}], Conflicts: []model.Reservation{}}
	if res.Status.Active() {
		c, err := s.Rec.Conflicts(r.Context(), res)
		if err != nil {
			return v, err
		}
		v.Conflicts = nonNil(c)
	}
	return v, nil
}

func (s *Server) channelNames(r *http.Request) (map[model.ServiceKey]string, error) {
	chs, err := s.DB.ListChannels(r.Context(), "", false)
	if err != nil {
		return nil, err
	}
	m := map[model.ServiceKey]string{}
	for _, c := range chs {
		m[c.Key()] = c.Name
	}
	return m, nil
}

// listReservations: ?status=active (default) | all.
func (s *Server) listReservations(w http.ResponseWriter, r *http.Request) {
	f := db.ReservationFilter{Statuses: []model.ReservationStatus{model.StatusScheduled, model.StatusRecording}}
	switch r.URL.Query().Get("status") {
	case "", "active":
	case "all":
		f = db.ReservationFilter{}
	default:
		writeError(w, http.StatusBadRequest, "status must be active or all")
		return
	}
	rs, err := s.DB.ListReservations(r.Context(), f)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	names, err := s.channelNames(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	rules, err := s.ruleNames(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]reservationView, 0, len(rs))
	for _, res := range rs {
		v, err := s.view(r, res, names)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		v.RuleName = rules[res.RuleID]
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createReservation(w http.ResponseWriter, r *http.Request) {
	var key model.ProgramKey
	if !decodeJSON(w, r, &key) {
		return
	}
	res, conflicts, err := s.Rec.Reserve(r.Context(), key)
	switch {
	case errors.Is(err, recorder.ErrProgramNotFound), errors.Is(err, recorder.ErrNoChannel):
		writeError(w, http.StatusNotFound, err.Error())
		return
	case errors.Is(err, recorder.ErrProgramEnded):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	case errors.Is(err, db.ErrAlreadyReserved):
		writeError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	names, err := s.channelNames(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, reservationView{
		Reservation: res, Conflicts: nonNil(conflicts),
		ChannelName: names[model.ServiceKey{NetworkID: res.NetworkID, ServiceID: res.ServiceID}],
	})
}

func (s *Server) cancelReservation(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	err := s.Rec.Cancel(r.Context(), id)
	if errors.Is(err, recorder.ErrNotActive) {
		if _, gerr := s.DB.GetReservation(r.Context(), id); errors.Is(gerr, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- recordings ---

type recordingView struct {
	model.Recording
	Title       string    `json:"title"`
	ChannelName string    `json:"channel_name"`
	Start       time.Time `json:"program_start"`
	End         time.Time `json:"program_end"`
	FileExists  bool      `json:"file_exists"` // TS
	MP4Exists   bool      `json:"mp4_exists"`
	// EncodeProgress は実行中のエンコードの進み具合（0〜1）
	EncodeProgress *float64 `json:"encode_progress"`
}

func (s *Server) listRecordings(w http.ResponseWriter, r *http.Request) {
	recs, err := s.DB.ListRecordings(r.Context(), 200)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	names, err := s.channelNames(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]recordingView, 0, len(recs))
	for _, rec := range recs {
		v := recordingView{Recording: rec}
		if res, err := s.DB.GetReservation(r.Context(), rec.ReservationID); err == nil {
			v.Title, v.Start, v.End = res.Title, res.Start, res.End
			v.ChannelName = names[model.ServiceKey{NetworkID: res.NetworkID, ServiceID: res.ServiceID}]
		}
		if fi, err := os.Stat(rec.Path); err == nil {
			v.FileExists = true
			v.Size = fi.Size() // 録画中でも現在のサイズを返す
		}
		if rec.Encode.Path != "" {
			if fi, err := os.Stat(rec.Encode.Path); err == nil {
				v.MP4Exists = true
				v.Encode.Size = fi.Size()
			}
		}
		if s.Enc != nil {
			if p, ok := s.Enc.Progress(rec.ID); ok {
				v.EncodeProgress = &p
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) recordingFile(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.recording(w, r)
	if ok {
		s.serveFile(w, r, rec.Path, "video/mp2t", fmt.Sprintf("recording-%d.ts", rec.ID), "attachment")
	}
}

// recordingMP4 serves the encoded MP4 inline so that browsers can play it.
func (s *Server) recordingMP4(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.recording(w, r)
	if !ok {
		return
	}
	if rec.Encode.Status != model.EncodeDone || rec.Encode.Path == "" {
		writeError(w, http.StatusNotFound, "not encoded")
		return
	}
	disp := "inline"
	if r.URL.Query().Get("download") != "" {
		disp = "attachment"
	}
	s.serveFile(w, r, rec.Encode.Path, "video/mp4", fmt.Sprintf("recording-%d.mp4", rec.ID), disp)
}

func (s *Server) recording(w http.ResponseWriter, r *http.Request) (model.Recording, bool) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return model.Recording{}, false
	}
	rec, err := s.DB.GetRecording(r.Context(), id)
	if err != nil {
		s.internalError(w, r, err)
		return rec, false
	}
	return rec, true
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, path, ctype, fallbackName, disposition string) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "file not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`,
		disposition, fallbackName, url.PathEscape(filepath.Base(path))))
	http.ServeContent(w, r, "", fi.ModTime(), f) // Range 対応
}

// deleteRecording removes files of a recording.
//
//	?target=ts  (default) the TS only; the entry stays while an MP4 remains
//	?target=all the TS and the MP4, and the entry
func (s *Server) deleteRecording(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.recording(w, r)
	if !ok {
		return
	}
	target := r.URL.Query().Get("target")
	if target == "" {
		target = "ts"
	}
	if target != "ts" && target != "all" {
		writeError(w, http.StatusBadRequest, "target must be ts or all")
		return
	}
	if rec.Status == model.StatusRecording {
		writeError(w, http.StatusConflict, "録画中は削除できません")
		return
	}
	if rec.Encode.Status.Active() {
		writeError(w, http.StatusConflict, "エンコード中は削除できません。先にエンコードを中止してください")
		return
	}
	remove := func(p string) error {
		if p == "" {
			return nil
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		s.Log.Info("file deleted", "recording", rec.ID, "path", p)
		return nil
	}
	if err := remove(rec.Path); err != nil {
		s.internalError(w, r, err)
		return
	}
	mp4Left := false
	if target == "all" {
		if err := remove(rec.Encode.Path); err != nil {
			s.internalError(w, r, err)
			return
		}
	} else if rec.Encode.Path != "" {
		_, err := os.Stat(rec.Encode.Path)
		mp4Left = err == nil
	}
	if !mp4Left {
		if err := s.DB.DeleteRecording(r.Context(), rec.ID); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) startEncode(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	if s.Enc == nil {
		writeError(w, http.StatusServiceUnavailable, "encoder not running")
		return
	}
	switch err := s.Enc.Enqueue(r.Context(), id); {
	case errors.Is(err, encoder.ErrNotFinished), errors.Is(err, encoder.ErrAlreadyQueued):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, encoder.ErrNoSource):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case err != nil:
		s.internalError(w, r, err)
	default:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
	}
}

func (s *Server) cancelEncode(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	if s.Enc == nil {
		writeError(w, http.StatusServiceUnavailable, "encoder not running")
		return
	}
	switch err := s.Enc.Cancel(r.Context(), id); {
	case errors.Is(err, encoder.ErrNotActive):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		s.internalError(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// --- tuners / epg ---

func (s *Server) tuners(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Tuners.Status())
}

func (s *Server) epgStatus(w http.ResponseWriter, r *http.Request) {
	job, ok, err := s.DB.LastEpgJob(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp := map[string]any{"running": s.EPG != nil && s.EPG.Running(), "last_job": nil}
	if ok {
		resp["last_job"] = map[string]any{
			"started_at": job.StartedAt, "ended_at": nullTime(job.EndedAt), "status": job.Status, "detail": job.Detail,
		}
	}
	if s.EPG != nil {
		if next, err := epg.NextRun(s.now(), s.EPG.DailyAt); err == nil {
			resp["next_run"] = next
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) epgUpdate(w http.ResponseWriter, r *http.Request) {
	if s.EPG == nil {
		writeError(w, http.StatusServiceUnavailable, "epg scheduler not running")
		return
	}
	if !s.EPG.Trigger() {
		writeError(w, http.StatusConflict, "epg update already running")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "started"})
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// --- system ---

// 録画1秒あたりのおおよそのバイト数（実測: 地デジ 1.7MB/s、BS 2.2MB/s）
var bytesPerSecond = map[config.BroadcastType]float64{config.GR: 1.75e6, config.BS: 2.3e6, config.CS: 2.3e6}

// system reports disk space of the recording directory and how much the
// remaining parts of active reservations will roughly need.
func (s *Server) system(w http.ResponseWriter, r *http.Request) {
	u, err := s.Rec.Disk()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	rs, err := s.DB.ListReservations(r.Context(), db.ReservationFilter{
		Statuses: []model.ReservationStatus{model.StatusScheduled, model.StatusRecording},
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := s.now()
	var need float64
	for _, res := range rs {
		from := res.Start
		if from.Before(now) {
			from = now
		}
		if d := res.End.Sub(from); d > 0 {
			need += d.Seconds() * bytesPerSecond[res.Type]
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"disk":              u,
		"min_free":          s.Rec.MinFree,
		"stop_free":         s.Rec.StopFree,
		"reservations_need": uint64(need),
	})
}

// ui returns settings for the web UI ([ui] in the config).
func (s *Server) ui(w http.ResponseWriter, r *http.Request) {
	links := s.Links
	if links == nil {
		links = []config.Link{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": links})
}

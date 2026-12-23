package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/disk"
	"videoserver/internal/model"
	"videoserver/internal/recorder"
	"videoserver/internal/tuner"
)

var t0 = time.Date(2026, 11, 26, 21, 0, 0, 0, time.Local)

type env struct {
	srv *httptest.Server
	db  *db.DB
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	d.UpsertChannels(ctx, []model.Channel{
		{Type: config.GR, Channel: "27", NetworkID: 32736, ServiceID: 1024, Name: "NHK総合"},
		{Type: config.GR, Channel: "26", NetworkID: 32736, ServiceID: 1032, Name: "Eテレ"},
		{Type: config.GR, Channel: "25", NetworkID: 32737, ServiceID: 1040, Name: "日テレ"},
		{Type: config.BS, Channel: "BS15_0", NetworkID: 4, ServiceID: 101, Name: "NHK BS"},
	})
	var ps []model.Program
	add := func(nid, sid, eid int, start time.Time, min int, title string) {
		ps = append(ps, model.Program{
			ProgramKey: model.ProgramKey{NetworkID: nid, ServiceID: sid, EventID: eid},
			Start:      start, End: start.Add(time.Duration(min) * time.Minute), Title: title, Genre: "ニュース／報道",
			Detail: "detail " + title, Extended: []model.ExtItem{{Description: "出演者", Item: "誰か"}},
		})
	}
	add(32736, 1024, 1, t0, 60, "ニュース")
	add(32736, 1024, 2, t0.Add(time.Hour), 60, "ドラマ")
	add(32736, 1032, 3, t0, 60, "Eテレ番組")
	add(32737, 1040, 4, t0.Add(30*time.Minute), 30, "日テレ番組")
	add(4, 101, 5, t0, 120, "BS番組")
	add(32736, 1024, 9, t0.Add(-48*time.Hour), 60, "過去")
	if _, err := d.UpsertPrograms(ctx, ps, t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tuners := tuner.NewManager([]config.Tuner{
		{Device: "s0", Types: []config.BroadcastType{config.BS}},
		{Device: "t0", Types: []config.BroadcastType{config.GR}},
		{Device: "t1", Types: []config.BroadcastType{config.GR}},
	})
	now := func() time.Time { return t0.Add(-2 * time.Hour) }
	rec := &recorder.Service{DB: d, Tuners: tuners, Log: log, Dir: t.TempDir(), Now: now, MinFree: 10e9,
		DiskStat: func(dir string) (disk.Usage, error) { return disk.Usage{Path: dir, Total: 100e9, Free: 40e9}, nil }}
	s := &Server{DB: d, Rec: rec, Tuners: tuners, Log: log, Now: now}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &env{srv: srv, db: d}
}

func (e *env) do(t *testing.T, method, path, body string, out any) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
	return resp
}

type guide struct {
	Channels []struct {
		Name     string `json:"name"`
		Programs []struct {
			EventID     int    `json:"event_id"`
			Title       string `json:"title"`
			Reservation *struct {
				ID       int64  `json:"id"`
				Status   string `json:"status"`
				Conflict bool   `json:"conflict"`
			} `json:"reservation"`
		} `json:"programs"`
	} `json:"channels"`
}

func (e *env) guide(t *testing.T, typ string) guide {
	t.Helper()
	var g guide
	from := url.QueryEscape(t0.Add(-time.Hour).Format(time.RFC3339))
	if resp := e.do(t, "GET", "/api/programs?type="+typ+"&from="+from, "", &g); resp.StatusCode != 200 {
		t.Fatalf("guide status %d", resp.StatusCode)
	}
	return g
}

func TestGuideAndReserve(t *testing.T) {
	e := setup(t)
	g := e.guide(t, "GR")
	// order: GR by physical channel → 25 日テレ, 26 Eテレ, 27 NHK
	names := []string{}
	for _, c := range g.Channels {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "日テレ,Eテレ,NHK総合" {
		t.Errorf("channels = %v", names)
	}
	nhk := g.Channels[2]
	if len(nhk.Programs) != 2 || nhk.Programs[0].Title != "ニュース" || nhk.Programs[0].Reservation != nil {
		t.Errorf("NHK programs = %+v", nhk.Programs)
	}

	var created struct {
		ID          int64             `json:"id"`
		Status      string            `json:"status"`
		Title       string            `json:"title"`
		ChannelName string            `json:"channel_name"`
		Conflicts   []json.RawMessage `json:"conflicts"`
	}
	resp := e.do(t, "POST", "/api/reservations", `{"network_id":32736,"service_id":1024,"event_id":1}`, &created)
	if resp.StatusCode != 201 || created.Status != "scheduled" || created.Title != "ニュース" || created.ChannelName != "NHK総合" || len(created.Conflicts) != 0 {
		t.Fatalf("create = %d %+v", resp.StatusCode, created)
	}
	g = e.guide(t, "GR")
	if r := g.Channels[2].Programs[0].Reservation; r == nil || r.ID != created.ID || r.Conflict {
		t.Errorf("guide reservation = %+v", r)
	}

	// errors
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"network_id":32736,"service_id":1024,"event_id":1}`, 409},
		{`{"network_id":32736,"service_id":1024,"event_id":999}`, 404},
		{`{"network_id":32736,"service_id":1024,"event_id":9}`, 422},
		{`{"network_id":"x"}`, 400},
		{`{"nid":1}`, 400},
	} {
		var errBody map[string]string
		if resp := e.do(t, "POST", "/api/reservations", tc.body, &errBody); resp.StatusCode != tc.code || errBody["error"] == "" {
			t.Errorf("POST %s = %d %v, want %d", tc.body, resp.StatusCode, errBody, tc.code)
		}
	}
}

func TestConflictReported(t *testing.T) {
	e := setup(t)
	e.do(t, "POST", "/api/reservations", `{"network_id":32736,"service_id":1024,"event_id":1}`, nil)
	e.do(t, "POST", "/api/reservations", `{"network_id":32736,"service_id":1032,"event_id":3}`, nil)
	var third struct {
		Conflicts []struct {
			Title string `json:"title"`
		} `json:"conflicts"`
	}
	e.do(t, "POST", "/api/reservations", `{"network_id":32737,"service_id":1040,"event_id":4}`, &third)
	if len(third.Conflicts) != 2 {
		t.Errorf("conflicts = %+v", third.Conflicts)
	}
	// BS is unaffected
	var bs struct {
		Conflicts []json.RawMessage `json:"conflicts"`
	}
	e.do(t, "POST", "/api/reservations", `{"network_id":4,"service_id":101,"event_id":5}`, &bs)
	if len(bs.Conflicts) != 0 {
		t.Errorf("bs conflicts = %d", len(bs.Conflicts))
	}
	conflicted := 0
	for _, c := range e.guide(t, "GR").Channels {
		for _, p := range c.Programs {
			if p.Reservation != nil && p.Reservation.Conflict {
				conflicted++
			}
		}
	}
	if conflicted != 3 {
		t.Errorf("conflicted in guide = %d, want 3", conflicted)
	}
}

func TestCancelAndList(t *testing.T) {
	e := setup(t)
	var r struct{ ID int64 }
	e.do(t, "POST", "/api/reservations", `{"network_id":32736,"service_id":1024,"event_id":2}`, &r)

	var list []struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	e.do(t, "GET", "/api/reservations", "", &list)
	if len(list) != 1 || list[0].ID != r.ID {
		t.Fatalf("list = %+v", list)
	}
	if resp := e.do(t, "DELETE", "/api/reservations/"+itoa(r.ID), "", nil); resp.StatusCode != 204 {
		t.Errorf("delete = %d", resp.StatusCode)
	}
	if resp := e.do(t, "DELETE", "/api/reservations/"+itoa(r.ID), "", nil); resp.StatusCode != 409 {
		t.Errorf("second delete = %d", resp.StatusCode)
	}
	if resp := e.do(t, "DELETE", "/api/reservations/12345", "", nil); resp.StatusCode != 404 {
		t.Errorf("unknown delete = %d", resp.StatusCode)
	}
	e.do(t, "GET", "/api/reservations", "", &list)
	if len(list) != 0 {
		t.Errorf("active after cancel = %+v", list)
	}
	e.do(t, "GET", "/api/reservations?status=all", "", &list)
	if len(list) != 1 || list[0].Status != "cancelled" {
		t.Errorf("all = %+v", list)
	}
}

func TestProgramDetailAndChannelToggle(t *testing.T) {
	e := setup(t)
	var p struct {
		Title    string          `json:"title"`
		Detail   string          `json:"detail"`
		Extended []model.ExtItem `json:"extended"`
		Channel  struct {
			Name string `json:"name"`
		} `json:"channel"`
	}
	if resp := e.do(t, "GET", "/api/programs/4/101/5", "", &p); resp.StatusCode != 200 || p.Title != "BS番組" || p.Channel.Name != "NHK BS" || len(p.Extended) != 1 {
		t.Errorf("detail = %d %+v", resp.StatusCode, p)
	}
	if resp := e.do(t, "GET", "/api/programs/4/101/77", "", nil); resp.StatusCode != 404 {
		t.Errorf("missing detail = %d", resp.StatusCode)
	}

	var chs []model.Channel
	e.do(t, "GET", "/api/channels?type=BS", "", &chs)
	if len(chs) != 1 {
		t.Fatalf("channels = %+v", chs)
	}
	if resp := e.do(t, "PATCH", "/api/channels/"+itoa(chs[0].ID), `{"enabled":false}`, nil); resp.StatusCode != 204 {
		t.Errorf("patch = %d", resp.StatusCode)
	}
	if g := e.guide(t, "BS"); len(g.Channels) != 0 {
		t.Errorf("disabled channel still in guide")
	}
}

func TestRecordingDownload(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	res, _ := e.db.CreateReservation(ctx, model.Reservation{ProgramKey: model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: 5}, Type: config.BS, Title: "BS番組", Start: t0, End: t0.Add(time.Hour)})
	path := filepath.Join(t.TempDir(), "20261126-2100_NHK BS_BS番組.ts")
	os.WriteFile(path, []byte("0123456789"), 0o644)
	id, _ := e.db.CreateRecording(ctx, model.Recording{ReservationID: res.ID, Path: path, Device: "s0", StartedAt: t0})

	var recs []struct {
		ID          int64  `json:"id"`
		Title       string `json:"title"`
		ChannelName string `json:"channel_name"`
		Size        int64  `json:"size"`
		FileExists  bool   `json:"file_exists"`
	}
	e.do(t, "GET", "/api/recordings", "", &recs)
	if len(recs) != 1 || recs[0].Title != "BS番組" || recs[0].ChannelName != "NHK BS" || recs[0].Size != 10 || !recs[0].FileExists {
		t.Errorf("recordings = %+v", recs)
	}

	req, _ := http.NewRequest("GET", e.srv.URL+"/api/recordings/"+itoa(id)+"/file", nil)
	req.Header.Set("Range", "bytes=2-4")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || string(body) != "234" || !strings.Contains(resp.Header.Get("Content-Disposition"), "UTF-8''") {
		t.Errorf("download = %d %q %v", resp.StatusCode, body, resp.Header)
	}
	if resp := e.do(t, "GET", "/api/recordings/999/file", "", nil); resp.StatusCode != 404 {
		t.Errorf("missing recording = %d", resp.StatusCode)
	}
}

func TestMisc(t *testing.T) {
	e := setup(t)
	var tuners []tuner.Status
	e.do(t, "GET", "/api/tuners", "", &tuners)
	if len(tuners) != 3 || tuners[0].Busy {
		t.Errorf("tuners = %+v", tuners)
	}
	var st map[string]any
	if resp := e.do(t, "GET", "/api/epg", "", &st); resp.StatusCode != 200 || st["running"] != false {
		t.Errorf("epg status = %d %v", resp.StatusCode, st)
	}
	if resp := e.do(t, "POST", "/api/epg/update", "", nil); resp.StatusCode != 503 {
		t.Errorf("epg update without scheduler = %d", resp.StatusCode)
	}
	var errBody map[string]string
	if resp := e.do(t, "GET", "/api/nope", "", &errBody); resp.StatusCode != 404 || errBody["error"] == "" {
		t.Errorf("unknown api = %d", resp.StatusCode)
	}
	if resp := e.do(t, "GET", "/api/programs?from=bad", "", nil); resp.StatusCode != 400 {
		t.Errorf("bad from = %d", resp.StatusCode)
	}
	if resp := e.do(t, "GET", "/api/programs?from=0&to=99999999999", "", nil); resp.StatusCode != 400 {
		t.Errorf("huge range = %d", resp.StatusCode)
	}
}

func itoa(i int64) string { return strconv.FormatInt(i, 10) }

func TestChannelOrderAndSystem(t *testing.T) {
	e := setup(t)
	var chs []model.Channel
	e.do(t, "GET", "/api/channels?type=GR", "", &chs)
	// NHK総合, Eテレ, 日テレ の順にする
	body := fmt.Sprintf(`{"ids":[%d,%d,%d]}`, chs[2].ID, chs[1].ID, chs[0].ID)
	if resp := e.do(t, "PUT", "/api/channels/order", body, nil); resp.StatusCode != 204 {
		t.Fatalf("order status %d", resp.StatusCode)
	}
	var names []string
	for _, c := range e.guide(t, "GR").Channels {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "NHK総合,Eテレ,日テレ" {
		t.Errorf("order = %v", names)
	}
	if resp := e.do(t, "PUT", "/api/channels/order", `{"ids":[]}`, nil); resp.StatusCode != 400 {
		t.Errorf("empty ids status %d", resp.StatusCode)
	}

	// 60分の地デジ予約 → 約 6.3GB 必要
	e.do(t, "POST", "/api/reservations", `{"network_id":32736,"service_id":1024,"event_id":1}`, nil)
	var sys struct {
		Disk             disk.Usage `json:"disk"`
		MinFree          uint64     `json:"min_free"`
		ReservationsNeed uint64     `json:"reservations_need"`
	}
	e.do(t, "GET", "/api/system", "", &sys)
	if sys.Disk.Free != 40e9 || sys.MinFree != 10e9 || sys.ReservationsNeed != 6300e6 {
		t.Errorf("system = %+v", sys)
	}
}

func TestDeleteRecordingAndMP4(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	res, _ := e.db.CreateReservation(ctx, model.Reservation{ProgramKey: model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: 5}, Type: config.BS, Title: "BS番組", Start: t0, End: t0.Add(time.Hour)})
	dir := t.TempDir()
	newRec := func(name string, encoded bool) (int64, string, string) {
		ts := filepath.Join(dir, name+".ts")
		mp4 := filepath.Join(dir, name+".mp4")
		os.WriteFile(ts, []byte("TS"), 0o644)
		id, _ := e.db.CreateRecording(ctx, model.Recording{ReservationID: res.ID, Path: ts, Device: "s0", StartedAt: t0})
		e.db.FinishRecording(ctx, id, model.StatusDone, 2, "")
		if encoded {
			os.WriteFile(mp4, []byte("MP4!"), 0o644)
			e.db.SetEncode(ctx, id, model.Encode{Status: model.EncodeDone, Path: mp4, Size: 4, EncodedAt: t0})
		}
		return id, ts, mp4
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }

	// エンコード済み: TS だけ消すと MP4 と一覧の行は残る
	id, ts, mp4 := newRec("a", true)
	var recs []struct {
		ID        int64 `json:"id"`
		MP4Exists bool  `json:"mp4_exists"`
		Encode    struct {
			Status string `json:"status"`
			Size   int64  `json:"size"`
		} `json:"encode"`
	}
	e.do(t, "GET", "/api/recordings", "", &recs)
	if len(recs) != 1 || !recs[0].MP4Exists || recs[0].Encode.Status != "done" || recs[0].Encode.Size != 4 {
		t.Errorf("recordings = %+v", recs)
	}
	resp, err := http.Get(e.srv.URL + "/api/recordings/" + itoa(id) + "/mp4")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "MP4!" || resp.Header.Get("Content-Type") != "video/mp4" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline") {
		t.Errorf("mp4 = %q %v", body, resp.Header)
	}
	if r := e.do(t, "DELETE", "/api/recordings/"+itoa(id), "", nil); r.StatusCode != 204 {
		t.Fatalf("delete ts = %d", r.StatusCode)
	}
	if exists(ts) || !exists(mp4) {
		t.Errorf("after delete ts: ts=%v mp4=%v", exists(ts), exists(mp4))
	}
	if _, err := e.db.GetRecording(ctx, id); err != nil {
		t.Errorf("entry should remain: %v", err)
	}
	// 全部消すと行もなくなる
	if r := e.do(t, "DELETE", "/api/recordings/"+itoa(id)+"?target=all", "", nil); r.StatusCode != 204 {
		t.Fatalf("delete all = %d", r.StatusCode)
	}
	if exists(mp4) {
		t.Error("mp4 not deleted")
	}
	if r := e.do(t, "GET", "/api/recordings/"+itoa(id)+"/mp4", "", nil); r.StatusCode != 404 {
		t.Errorf("deleted entry = %d", r.StatusCode)
	}

	// 未エンコード: TS を消すと行も消える
	id2, ts2, _ := newRec("b", false)
	e.do(t, "DELETE", "/api/recordings/"+itoa(id2), "", nil)
	if exists(ts2) {
		t.Error("ts not deleted")
	}
	if _, err := e.db.GetRecording(ctx, id2); err == nil {
		t.Error("entry should be gone")
	}

	// 録画中・エンコード中は消せない
	id3, ts3, _ := newRec("c", false)
	e.db.SetEncode(ctx, id3, model.Encode{Status: model.EncodeRunning})
	if r := e.do(t, "DELETE", "/api/recordings/"+itoa(id3), "", nil); r.StatusCode != 409 || !exists(ts3) {
		t.Errorf("delete while encoding = %d", r.StatusCode)
	}
	id4, _ := e.db.CreateRecording(ctx, model.Recording{ReservationID: res.ID, Path: filepath.Join(dir, "d.ts"), Device: "s0", StartedAt: t0})
	if r := e.do(t, "DELETE", "/api/recordings/"+itoa(id4), "", nil); r.StatusCode != 409 {
		t.Errorf("delete while recording = %d", r.StatusCode)
	}
	if r := e.do(t, "DELETE", "/api/recordings/"+itoa(id3)+"?target=x", "", nil); r.StatusCode != 400 {
		t.Errorf("bad target = %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/api/recordings/"+itoa(id3)+"/encode", "", nil); r.StatusCode != 503 {
		t.Errorf("encode without encoder = %d", r.StatusCode)
	}
}

func TestBasePath(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	static := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ui:"+r.URL.Path) })
	s := &Server{DB: d, Log: log, Static: static, BasePath: "/videoserver",
		Links: []config.Link{{Label: "HOME", URL: "/"}}}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	get := func(p string) (*http.Response, string) {
		t.Helper()
		res, err := c.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}
	for _, tc := range []struct{ path, want string }{
		{"/videoserver/", "ui:/"},
		{"/videoserver/assets/x.js", "ui:/assets/x.js"},
		{"/videoserver/api/channels", "[]"},
		{"/videoserver/api/ui", `{"links":[{"label":"HOME","url":"/","new_tab":false}]}`},
	} {
		res, body := get(tc.path)
		if res.StatusCode != 200 || strings.TrimSpace(body) != tc.want {
			t.Errorf("GET %s = %d %q, want %q", tc.path, res.StatusCode, body, tc.want)
		}
	}
	if res, _ := get("/videoserver/api/ui"); res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("api Cache-Control = %q", res.Header.Get("Cache-Control"))
	}
	for _, p := range []string{"/videoserver", "/"} {
		res, _ := get(p)
		if res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != "/videoserver/" {
			t.Errorf("GET %s = %d Location=%q", p, res.StatusCode, res.Header.Get("Location"))
		}
	}
	for _, p := range []string{"/api/channels", "/videoserverx/", "/other"} {
		if res, _ := get(p); res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, res.StatusCode)
		}
	}
}

func TestSearch(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	// t0 + 3h に、タグ付きの番組を足す
	start := t0.Add(3 * time.Hour)
	e.db.UpsertPrograms(ctx, []model.Program{
		{ProgramKey: model.ProgramKey{NetworkID: 32736, ServiceID: 1024, EventID: 20}, Start: start, End: start.Add(time.Hour),
			Title: "ドラマ　ほんまもん（２５）【解】【字】【再】", Detail: "料理の世界に挑む",
			Categories: []model.Category{{Large: "ドラマ", Middle: "国内ドラマ"}}, Genre: "ドラマ"},
		{ProgramKey: model.ProgramKey{NetworkID: 32737, ServiceID: 1040, EventID: 21}, Start: start, End: start.Add(time.Hour),
			Title: "料理番組【字】", Detail: "簡単レシピ",
			Categories: []model.Category{{Large: "趣味／教育", Middle: "料理"}}, Genre: "趣味／教育"},
	}, t0.Add(-time.Hour))

	type res struct {
		Programs []struct {
			Title       string   `json:"title"`
			PlainTitle  string   `json:"plain_title"`
			Tags        []string `json:"tags"`
			ChannelName string   `json:"channel_name"`
		} `json:"programs"`
		Total int `json:"total"`
		Tags  []struct {
			Value string `json:"value"`
			Count int    `json:"count"`
		} `json:"tags"`
		Genres []struct {
			Value string `json:"value"`
			Count int    `json:"count"`
		} `json:"genres"`
	}
	get := func(q string) res {
		t.Helper()
		var out res
		if res := e.do(t, "GET", "/api/search?"+q, "", &out); res.StatusCode != 200 {
			t.Fatalf("search %s: %d", q, res.StatusCode)
		}
		return out
	}
	// 概要（detail）にもヒットする: 「料理」はタイトルと概要の両方
	if r := get("q=料理"); r.Total != 2 {
		t.Errorf("q=料理 total = %d", r.Total)
	}
	if r := get("q=料理+-レシピ"); r.Total != 1 || r.Programs[0].PlainTitle != "ドラマ　ほんまもん（２５）" {
		t.Errorf("exclude: %+v", r)
	}
	// タグで絞り込む（AND）
	r := get("q=料理&tags=字,再")
	if r.Total != 1 || r.Programs[0].ChannelName != "NHK総合" || len(r.Programs[0].Tags) != 3 {
		t.Errorf("tags: %+v", r)
	}
	// タグの件数はタグ以外の条件で数える
	tc := map[string]int{}
	for _, f := range r.Tags {
		tc[f.Value] = f.Count
	}
	if tc["字"] != 2 || tc["再"] != 1 || tc["解"] != 1 {
		t.Errorf("tag facets = %v", r.Tags)
	}
	if r := get("genre=趣味／教育&q=料理"); r.Total != 1 || r.Programs[0].Title != "料理番組【字】" {
		t.Errorf("genre: %+v", r)
	}
	// 種別
	if r := get("type=BS&q=料理"); r.Total != 0 {
		t.Errorf("type=BS: %+v", r)
	}
	// 終わった番組は出ない（now = t0-2h なので 48 時間前の「過去」は対象外）
	if r := get("q=過去"); r.Total != 0 {
		t.Errorf("past program found: %+v", r)
	}
	if res := e.do(t, "GET", "/api/search?type=XX", "", nil); res.StatusCode != 400 {
		t.Errorf("bad type: %d", res.StatusCode)
	}
}

func TestKeywordRules(t *testing.T) {
	e := setup(t)
	type ruleResp struct {
		Rule struct {
			ID      int64    `json:"id"`
			Name    string   `json:"name"`
			Tags    []string `json:"tags"`
			Enabled bool     `json:"enabled"`
			Skip    bool     `json:"skip_duplicates"`
		} `json:"rule"`
		Result struct {
			Added   int `json:"added"`
			Removed int `json:"removed"`
		} `json:"result"`
	}
	// 条件のないルールは作れない（除外だけも不可）
	for _, body := range []string{`{}`, `{"keyword":"-ニュース"}`, `{"keyword":"x","type":"XX"}`} {
		if res := e.do(t, "POST", "/api/rules", body, nil); res.StatusCode != 400 {
			t.Errorf("POST %s: %d", body, res.StatusCode)
		}
	}
	var created ruleResp
	if res := e.do(t, "POST", "/api/rules", `{"keyword":"番組","type":"GR"}`, &created); res.StatusCode != 201 {
		t.Fatalf("create: %d", res.StatusCode)
	}
	// Eテレ番組・日テレ番組（BS番組は種別が違う）。名前はキーワードから
	if created.Result.Added != 2 || created.Rule.Name != "番組" || !created.Rule.Enabled || created.Rule.Tags == nil || !created.Rule.Skip {
		t.Errorf("created = %+v", created)
	}

	var rules []struct {
		ID       int64 `json:"id"`
		Reserved int   `json:"reserved"`
		Next     *struct {
			Title       string `json:"title"`
			ChannelName string `json:"channel_name"`
		} `json:"next"`
	}
	e.do(t, "GET", "/api/rules", "", &rules)
	if len(rules) != 1 || rules[0].Reserved != 2 || rules[0].Next == nil || rules[0].Next.Title != "Eテレ番組" {
		t.Errorf("rules = %+v", rules)
	}

	// 予約一覧と番組表にルールが出る
	var rs []struct {
		Title    string `json:"title"`
		RuleID   int64  `json:"rule_id"`
		RuleName string `json:"rule_name"`
	}
	e.do(t, "GET", "/api/reservations", "", &rs)
	if len(rs) != 2 || rs[0].RuleName != "番組" || rs[0].RuleID != created.Rule.ID {
		t.Errorf("reservations = %+v", rs)
	}

	// 変更: 日テレだけにする → Eテレの予約が消える
	id := itoa(created.Rule.ID)
	var updated ruleResp
	if res := e.do(t, "PUT", "/api/rules/"+id, `{"name":"日テレ","keyword":"日テレ","enabled":true,"skip_duplicates":false}`, &updated); res.StatusCode != 200 {
		t.Fatalf("update: %d", res.StatusCode)
	}
	if updated.Result.Removed != 1 || updated.Result.Added != 0 || updated.Rule.Name != "日テレ" || updated.Rule.Skip {
		t.Errorf("updated = %+v", updated)
	}
	if res := e.do(t, "PUT", "/api/rules/999", `{"keyword":"x"}`, nil); res.StatusCode != 404 {
		t.Errorf("update missing: %d", res.StatusCode)
	}

	var del struct {
		Result struct {
			Removed int `json:"removed"`
		} `json:"result"`
	}
	if res := e.do(t, "DELETE", "/api/rules/"+id, "", &del); res.StatusCode != 200 || del.Result.Removed != 1 {
		t.Errorf("delete: %d %+v", res.StatusCode, del)
	}
	if res := e.do(t, "DELETE", "/api/rules/"+id, "", nil); res.StatusCode != 404 {
		t.Errorf("delete again: %d", res.StatusCode)
	}
	e.do(t, "GET", "/api/reservations", "", &rs)
	if len(rs) != 0 {
		t.Errorf("reservations left = %+v", rs)
	}
}

func TestSearchRebroadcasts(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	h := time.Hour
	prog := func(sid, eid int, start time.Time, title, detail string) model.Program {
		return model.Program{ProgramKey: model.ProgramKey{NetworkID: 32736, ServiceID: sid, EventID: eid},
			Start: start, End: start.Add(30 * time.Minute), Title: title, Detail: detail}
	}
	e.db.UpsertPrograms(ctx, []model.Program{
		prog(1024, 31, t0.Add(3*h), "忍たま「第二の段」【字】", "二"),
		prog(1032, 32, t0.Add(27*h), "忍たま「第二の段」【再】", "二"), // 31 の再放送
		prog(1032, 33, t0.Add(28*h), "忍たま「第一の段」【再】", "一"), // 録画済みの回
		prog(1032, 34, t0.Add(29*h), "忍たま「第三の段」【字】", "三"), // 初回
		prog(1024, 35, t0.Add(30*h), "忍たま「第四の段」", "四"),    // 初回は取り消し済み
		prog(1024, 36, t0.Add(31*h), "忍たま「第四の段」【再】", "四"), // → 予約対象
	}, t0.Add(-h))
	done, _ := e.db.CreateReservation(ctx, model.Reservation{
		ProgramKey: model.ProgramKey{NetworkID: 32736, ServiceID: 1024, EventID: 99}, Type: config.GR,
		Title: "忍たま「第一の段」", Detail: "一", Start: t0.Add(-72 * h), End: t0.Add(-71 * h)})
	e.db.SetReservationStatus(ctx, done.ID, model.StatusDone, "")
	cancelled, _ := e.db.CreateReservation(ctx, model.Reservation{
		ProgramKey: model.ProgramKey{NetworkID: 32736, ServiceID: 1024, EventID: 35}, Type: config.GR,
		Title: "忍たま「第四の段」", Detail: "四", Start: t0.Add(30 * h), End: t0.Add(30*h + 30*time.Minute)})
	e.db.SetReservationStatus(ctx, cancelled.ID, model.StatusCancelled, "")

	var res struct {
		Programs []struct {
			EventID       int `json:"event_id"`
			RebroadcastOf *struct {
				Start       time.Time `json:"start"`
				ChannelName string    `json:"channel_name"`
				Status      string    `json:"status"`
			} `json:"rebroadcast_of"`
		} `json:"programs"`
	}
	e.do(t, "GET", "/api/search?q=忍たま&dup=1", "", &res)
	got := map[int]string{}
	for _, p := range res.Programs {
		if p.RebroadcastOf != nil {
			got[p.EventID] = p.RebroadcastOf.ChannelName + "/" + p.RebroadcastOf.Status + "/" + p.RebroadcastOf.Start.Format("15")
		}
	}
	want := map[int]string{32: "NHK総合//00", 33: "NHK総合/done/21"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("rebroadcasts = %v, want %v", got, want)
	}
	// dup なしでは付けない
	e.do(t, "GET", "/api/search?q=忍たま", "", &res)
	for _, p := range res.Programs {
		if p.RebroadcastOf != nil {
			t.Errorf("rebroadcast_of without dup: %+v", p)
		}
	}
}

package db

import (
	"context"
	"testing"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/model"
)

func openTest(t *testing.T) *DB {
	t.Helper()
	d, err := Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestMigrateIdempotent(t *testing.T) {
	d := openTest(t)
	if err := d.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestUpsertChannelsKeepsEnabled(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	chs := []model.Channel{
		{Type: config.GR, Channel: "27", NetworkID: 32736, TransportStreamID: 32736, ServiceID: 1024, Name: "NHK"},
		{Type: config.BS, Channel: "BS15_0", NetworkID: 4, TransportStreamID: 16625, ServiceID: 101, Name: "NHK BS"},
	}
	added, err := d.UpsertChannels(ctx, chs)
	if err != nil || len(added) != 2 {
		t.Fatalf("added = %d, err = %v", len(added), err)
	}
	list, _ := d.ListChannels(ctx, "", false)
	if err := d.SetChannelEnabled(ctx, list[0].ID, false); err != nil {
		t.Fatal(err)
	}
	chs[0].Name = "NHK総合"
	added, err = d.UpsertChannels(ctx, chs)
	if err != nil || len(added) != 0 {
		t.Fatalf("second upsert added = %d, err = %v", len(added), err)
	}
	list, _ = d.ListChannels(ctx, config.GR, false)
	if len(list) != 1 || list[0].Name != "NHK総合" || list[0].Enabled {
		t.Errorf("GR channels = %+v", list)
	}
	enabled, _ := d.ListChannels(ctx, "", true)
	if len(enabled) != 1 || enabled[0].Type != config.BS {
		t.Errorf("enabled = %+v", enabled)
	}
}

func prog(eid int, start time.Time, min int, title string) model.Program {
	return model.Program{
		ProgramKey: model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: eid},
		Start:      start, End: start.Add(time.Duration(min) * time.Minute), Title: title,
		Categories: []model.Category{{Large: "ニュース／報道", Middle: "定時・総合"}}, Genre: "ニュース／報道",
	}
}

func TestUpsertPrograms(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	t0 := time.Date(2026, 11, 25, 18, 0, 0, 0, time.Local)
	day1 := t0.Add(-24 * time.Hour)

	st, err := d.UpsertPrograms(ctx, []model.Program{
		prog(1, t0, 30, "A"),
		prog(2, t0.Add(30*time.Minute), 30, "B"),
		prog(3, t0.Add(60*time.Minute), 60, "C"),
	}, day1)
	if err != nil || st.Inserted != 3 {
		t.Fatalf("first: %+v %v", st, err)
	}

	// 翌日のEPG: Aは時間変更、BとCは1つの特番(4)に差し替え
	st, err = d.UpsertPrograms(ctx, []model.Program{
		prog(1, t0, 35, "A"),
		prog(4, t0.Add(35*time.Minute), 85, "特番"),
	}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if st.Inserted != 1 || st.Updated != 1 || st.Removed != 2 {
		t.Errorf("stats = %+v", st)
	}
	if len(st.TimeChanged) != 1 || st.TimeChanged[0].EventID != 1 {
		t.Errorf("time changed = %+v", st.TimeChanged)
	}

	// 同じジョブ内の別キャプチャで同じ番組が来ても消えない
	st, err = d.UpsertPrograms(ctx, []model.Program{prog(4, t0.Add(35*time.Minute), 85, "特番")}, t0)
	if err != nil || st.Removed != 0 {
		t.Errorf("same job: %+v %v", st, err)
	}

	got, err := d.ListPrograms(ctx, ProgramFilter{From: t0, To: t0.Add(3 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].EventID != 1 || got[1].EventID != 4 {
		t.Fatalf("programs = %+v", got)
	}
	if got[0].End.Sub(got[0].Start) != 35*time.Minute || got[0].Categories[0].Middle != "定時・総合" || got[0].Extended == nil {
		t.Errorf("program A = %+v", got[0])
	}

	p, err := d.GetProgram(ctx, model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: 4})
	if err != nil || p.Title != "特番" {
		t.Errorf("get = %+v %v", p, err)
	}

	cov, _ := d.ProgramCoverage(ctx)
	if e := cov[model.ServiceKey{NetworkID: 4, ServiceID: 101}]; !e.Equal(t0.Add(120 * time.Minute)) {
		t.Errorf("coverage = %v", e)
	}

	n, err := d.PrunePrograms(ctx, t0.Add(36*time.Minute))
	if err != nil || n != 1 {
		t.Errorf("prune = %d %v", n, err)
	}
}

func TestEpgJobs(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	if _, ok, _ := d.LastEpgJob(ctx); ok {
		t.Fatal("expected no job")
	}
	id, err := d.StartEpgJob(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.FinishEpgJob(ctx, id, "done", "ok"); err != nil {
		t.Fatal(err)
	}
	j, ok, err := d.LastEpgJob(ctx)
	if err != nil || !ok || j.Status != "done" || j.EndedAt.IsZero() {
		t.Errorf("job = %+v ok=%v err=%v", j, ok, err)
	}
}

func TestChannelOrder(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	d.UpsertChannels(ctx, []model.Channel{
		{Type: config.GR, Channel: "21", NetworkID: 1, ServiceID: 1056, Name: "フジ"},
		{Type: config.GR, Channel: "25", NetworkID: 2, ServiceID: 1040, Name: "日テレ"},
		{Type: config.GR, Channel: "27", NetworkID: 3, ServiceID: 1024, Name: "NHK"},
	})
	names := func() (s []string) {
		list, _ := d.ListChannels(ctx, config.GR, false)
		for _, c := range list {
			s = append(s, c.Name)
		}
		return s
	}
	if got := names(); got[0] != "フジ" || got[2] != "NHK" {
		t.Fatalf("default order = %v", got)
	}
	list, _ := d.ListChannels(ctx, config.GR, false)
	// NHK, 日テレ を先頭に。指定しなかったフジは後ろ
	if err := d.SetChannelOrder(ctx, []int64{list[2].ID, list[1].ID}); err != nil {
		t.Fatal(err)
	}
	if got := names(); got[0] != "NHK" || got[1] != "日テレ" || got[2] != "フジ" {
		t.Errorf("order = %v", got)
	}
	if err := d.SetChannelOrder(ctx, []int64{999}); err == nil {
		t.Error("unknown id: want error")
	}
}

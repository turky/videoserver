package recorder

import (
	"context"
	"testing"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/model"
)

func reservationsOf(t *testing.T, d *db.DB) map[int]model.Reservation {
	t.Helper()
	rs, err := d.ListReservations(context.Background(), db.ReservationFilter{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]model.Reservation{}
	for _, r := range rs {
		out[r.EventID] = r
	}
	return out
}

func TestApplyRules(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, &fakeRecpt1{})
	now := time.Now().Truncate(time.Minute)
	s.Now = func() time.Time { return now }
	h := time.Hour
	addProgram(t, d, 32736, 1024, 1, now.Add(h), h, "ドラマ　ほんまもん【字】")
	addProgram(t, d, 32736, 1024, 2, now.Add(2*h), h, "ほんまもん【再】")
	addProgram(t, d, 32736, 1032, 3, now.Add(h), h, "ニュース")
	addProgram(t, d, 4, 101, 4, now.Add(h), h, "ほんまもん（BS）")
	addProgram(t, d, 32736, 1024, 5, now.Add(-2*h), h, "ほんまもん（終わった）")
	manual := addProgram(t, d, 32737, 1040, 6, now.Add(3*h), h, "ホンマモン特集")

	if _, _, err := s.Reserve(ctx, manual); err != nil {
		t.Fatal(err)
	}
	rule, err := d.CreateRule(ctx, model.KeywordRule{Name: "ほんまもん", Keyword: "ほんまもん -再", Type: config.GR, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.ApplyRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 1 だけ: 2 は「再」を除外、4 は BS、5 は終了済み、6 は手動の予約が先にある
	if res.Added != 1 || res.Removed != 0 {
		t.Fatalf("first run = %+v", res)
	}
	got := reservationsOf(t, d)
	if got[1].RuleID != rule.ID || got[6].RuleID != 0 || len(got) != 2 {
		t.Fatalf("reservations = %+v", got)
	}

	// もう一度実行しても増えない
	if res, _ := s.ApplyRules(ctx); res != (RuleResult{}) {
		t.Errorf("second run = %+v", res)
	}

	// ユーザーが取り消した番組は、また予約しない
	if err := s.Cancel(ctx, got[1].ID); err != nil {
		t.Fatal(err)
	}
	if res, _ := s.ApplyRules(ctx); res.Added != 0 {
		t.Errorf("cancelled program reserved again: %+v", res)
	}

	// 条件を変えると、合わなくなった予約は消え、合うようになった番組を予約する
	rule.Keyword, rule.Type = "ほんまもん", ""
	if _, err := d.UpdateRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if res, _ := s.ApplyRules(ctx); res.Added != 2 { // 2 と 4
		t.Errorf("widened = %+v", res)
	}
	rule.Keyword = "ほんまもん -BS"
	if _, err := d.UpdateRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if res, _ := s.ApplyRules(ctx); res.Removed != 1 || res.Added != 0 {
		t.Errorf("narrowed = %+v", res)
	}
	got = reservationsOf(t, d)
	if _, ok := got[4]; ok {
		t.Errorf("BS reservation not withdrawn: %+v", got[4])
	}

	// 無効にすると予約を取り下げる。手動の予約と取り消し済みは残る
	rule.Enabled = false
	if _, err := d.UpdateRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if res, _ := s.ApplyRules(ctx); res.Removed != 1 {
		t.Errorf("disabled = %+v", res)
	}
	got = reservationsOf(t, d)
	if len(got) != 2 || got[1].Status != model.StatusCancelled || got[6].Status != model.StatusScheduled {
		t.Errorf("after disable = %+v", got)
	}
}

func TestApplyRulesKeepsStartedAndDeleteRule(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, &fakeRecpt1{})
	now := time.Now().Truncate(time.Minute)
	s.Now = func() time.Time { return now }
	addProgram(t, d, 32736, 1024, 1, now.Add(-10*time.Minute), time.Hour, "将棋の時間【字】")
	addProgram(t, d, 32736, 1024, 2, now.Add(24*time.Hour), time.Hour, "将棋の時間【字】")
	addProgram(t, d, 32736, 1032, 3, now.Add(24*time.Hour), time.Hour, "囲碁の時間【字】")

	// タグだけ・ジャンルだけの条件でもよい。除外だけの条件は何も予約しない
	if _, err := d.CreateRule(ctx, model.KeywordRule{Name: "除外だけ", Keyword: "-将棋", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	rule, _ := d.CreateRule(ctx, model.KeywordRule{Name: "将棋", Keyword: "将棋", Enabled: true})
	if res, _ := s.ApplyRules(ctx); res.Added != 2 { // 放送中の 1 も
		t.Fatalf("apply = %+v", res)
	}

	// 放送中（開始済み）の予約は条件から外れても消さない
	rule.Keyword = "囲碁"
	d.UpdateRule(ctx, rule)
	if res, _ := s.ApplyRules(ctx); res.Removed != 1 || res.Added != 1 {
		t.Errorf("changed = %+v", res)
	}
	got := reservationsOf(t, d)
	if got[1].RuleID != rule.ID {
		t.Errorf("started reservation removed: %+v", got)
	}

	// ルールを消すと、始まっていない予約も消える。始まったものは手動の予約として残る
	res, err := s.DeleteRule(ctx, rule.ID)
	if err != nil || res.Removed != 1 {
		t.Fatalf("delete = %+v, %v", res, err)
	}
	got = reservationsOf(t, d)
	if len(got) != 1 || got[1].RuleID != 0 || got[1].Status != model.StatusScheduled {
		t.Errorf("after delete = %+v", got)
	}
	if _, err := s.DeleteRule(ctx, rule.ID); err == nil {
		t.Error("deleting a missing rule succeeded")
	}
}

func addProgramDetail(t *testing.T, d *db.DB, nid, sid, eid int, start time.Time, dur time.Duration, title, detail string) model.ProgramKey {
	t.Helper()
	k := model.ProgramKey{NetworkID: nid, ServiceID: sid, EventID: eid}
	if _, err := d.UpsertPrograms(context.Background(), []model.Program{{ProgramKey: k, Start: start, End: start.Add(dur), Title: title, Detail: detail}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestApplyRulesSkipsRebroadcasts(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, &fakeRecpt1{})
	now := time.Now().Truncate(time.Minute)
	s.Now = func() time.Time { return now }
	h := time.Hour
	const detail = "乱太郎たちが探し物をする"
	// 第1回は録画済み（過去の予約。番組表からは消えている）
	done, err := d.CreateReservation(ctx, model.Reservation{
		ProgramKey: model.ProgramKey{NetworkID: 32736, ServiceID: 1032, EventID: 100}, Type: config.GR,
		Title: "忍たま乱太郎「第一の段」【字】", Detail: "第一の概要", Start: now.Add(-48 * h), End: now.Add(-47 * h),
	})
	if err != nil {
		t.Fatal(err)
	}
	d.SetReservationStatus(ctx, done.ID, model.StatusDone, "")

	addProgramDetail(t, d, 32736, 1032, 1, now.Add(2*h), h, "忍たま乱太郎「第一の段」【再】", "第一の概要")     // 録画済みの再放送
	addProgramDetail(t, d, 32736, 1032, 2, now.Add(3*h), h, "忍たま乱太郎「同室の探し物の段」【字】", detail)  // 初回
	addProgramDetail(t, d, 32736, 1024, 3, now.Add(26*h), h, "忍たま乱太郎「同室の探し物の段」【再】", detail) // その再放送
	addProgramDetail(t, d, 32736, 1032, 4, now.Add(27*h), h, "忍たま乱太郎「同室の探し物の段」", "")        // 概要なしの再放送
	// タイトルが毎回同じでも、概要が違えば別の回
	addProgramDetail(t, d, 32736, 1024, 5, now.Add(4*h), h, "忍たま乱太郎ミニ", "ミニの一回目")
	addProgramDetail(t, d, 32736, 1024, 6, now.Add(28*h), h, "忍たま乱太郎ミニ", "ミニの二回目")

	rule, _ := d.CreateRule(ctx, model.KeywordRule{Name: "忍たま", Keyword: "忍たま", Enabled: true, SkipDuplicates: true})
	res, err := s.ApplyRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := reservationsOf(t, d)
	if res.Added != 3 || res.Skipped != 3 {
		t.Errorf("result = %+v", res)
	}
	for eid, want := range map[int]bool{1: false, 2: true, 3: false, 4: false, 5: true, 6: true} {
		if _, ok := got[eid]; ok != want {
			t.Errorf("event %d reserved = %v, want %v", eid, ok, want)
		}
	}

	// 初回の予約を取り消すと、再放送を予約する（取り消しは「録った」に数えない）
	if err := s.Cancel(ctx, got[2].ID); err != nil {
		t.Fatal(err)
	}
	if res, _ := s.ApplyRules(ctx); res.Added != 1 {
		t.Errorf("after cancel = %+v", res)
	}
	if got = reservationsOf(t, d); got[3].RuleID != rule.ID || got[4].ID != 0 {
		t.Errorf("rebroadcast not reserved after cancel: %+v", got)
	}

	// 重複を許すと全部予約し、戻すと後の回の予約を取り下げる
	rule.SkipDuplicates = false
	d.UpdateRule(ctx, rule)
	if res, _ := s.ApplyRules(ctx); res.Added != 2 || res.Skipped != 0 { // 1 と 4（2 は取り消し済み）
		t.Errorf("duplicates allowed = %+v", res)
	}
	rule.SkipDuplicates = true
	d.UpdateRule(ctx, rule)
	if res, _ := s.ApplyRules(ctx); res.Removed != 2 {
		t.Errorf("duplicates skipped again = %+v", res)
	}
	got = reservationsOf(t, d)
	if _, ok := got[1]; ok {
		t.Errorf("rebroadcast of a recorded episode kept: %+v", got[1])
	}
	if got[3].Status != model.StatusScheduled {
		t.Errorf("first remaining airing withdrawn: %+v", got[3])
	}
}

// 録画中の Run ループは、予約が取り消されたり失敗したりすると、その再放送を予約し直す
func TestRunReservesRebroadcastAfterCancelAndMiss(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, &fakeRecpt1{})
	now := time.Now()
	h := time.Hour
	first := addProgramDetail(t, d, 32736, 1032, 1, now.Add(h), h, "忍たま「第二の段」", "二")
	addProgramDetail(t, d, 32736, 1024, 2, now.Add(24*h), h, "忍たま「第二の段」【再】", "二")
	addProgramDetail(t, d, 32736, 1024, 3, now.Add(48*h), h, "忍たま「第二の段」【再】", "二")
	d.CreateRule(ctx, model.KeywordRule{Name: "忍たま", Keyword: "忍たま", Enabled: true, SkipDuplicates: true})
	if res, err := s.ApplyRules(ctx); err != nil || res.Added != 1 {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	stop := runService(t, s)
	defer stop()

	got := reservationsOf(t, d)
	if err := s.Cancel(ctx, got[first.EventID].ID); err != nil {
		t.Fatal(err)
	}
	waitFor := func(eid int) model.Reservation {
		t.Helper()
		for range 100 {
			if r, ok := reservationsOf(t, d)[eid]; ok {
				return r
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("event %d not reserved: %+v", eid, reservationsOf(t, d))
		return model.Reservation{}
	}
	r2 := waitFor(2)

	// 放送時刻を過ぎても録れなかった（missed）場合も、次の再放送を予約する
	d.ExecContext(ctx, `UPDATE reservations SET start_at = ?, end_at = ? WHERE id = ?`,
		now.Add(-2*h).Unix(), now.Add(-h).Unix(), r2.ID)
	s.Notify()
	waitFor(3)
	if got := waitStatus(t, d, r2.ID, model.StatusFailed); got.Note == "" {
		t.Errorf("missed reservation = %+v", got)
	}
}

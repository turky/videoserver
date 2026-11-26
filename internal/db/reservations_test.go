package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/model"
)

func TestReservationLifecycle(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	t0 := time.Date(2026, 11, 26, 21, 0, 0, 0, time.Local)
	key := model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: 1}
	r, err := d.CreateReservation(ctx, model.Reservation{ProgramKey: key, Type: config.BS, Title: "A", Start: t0, End: t0.Add(time.Hour)})
	if err != nil || r.ID == 0 || r.Status != model.StatusScheduled {
		t.Fatalf("create = %+v %v", r, err)
	}
	if _, err := d.CreateReservation(ctx, model.Reservation{ProgramKey: key, Type: config.BS, Title: "A", Start: t0, End: t0.Add(time.Hour)}); !errors.Is(err, ErrAlreadyReserved) {
		t.Errorf("duplicate err = %v", err)
	}

	// guarded transitions
	if ok, _ := d.SetReservationStatus(ctx, r.ID, model.StatusDone, "", model.StatusRecording); ok {
		t.Error("scheduled -> done must not apply with from=recording")
	}
	if ok, _ := d.SetReservationStatus(ctx, r.ID, model.StatusRecording, "", model.StatusScheduled); !ok {
		t.Error("scheduled -> recording should apply")
	}
	if ok, _ := d.SetReservationStatus(ctx, r.ID, model.StatusCancelled, "by user", model.StatusScheduled, model.StatusRecording); !ok {
		t.Error("cancel should apply")
	}
	if ok, _ := d.SetReservationStatus(ctx, r.ID, model.StatusDone, "", model.StatusRecording); ok {
		t.Error("recorder must not overwrite a cancel")
	}
	got, _ := d.GetReservation(ctx, r.ID)
	if got.Status != model.StatusCancelled || got.Note != "by user" || !got.Start.Equal(t0) {
		t.Errorf("got = %+v", got)
	}

	// a cancelled reservation does not block re-reserving the event
	if _, err := d.CreateReservation(ctx, model.Reservation{ProgramKey: key, Type: config.BS, Title: "A", Start: t0, End: t0.Add(time.Hour)}); err != nil {
		t.Errorf("re-reserve: %v", err)
	}
	active, _ := d.ListReservations(ctx, ReservationFilter{Statuses: []model.ReservationStatus{model.StatusScheduled}})
	all, _ := d.ListReservations(ctx, ReservationFilter{})
	if len(active) != 1 || len(all) != 2 {
		t.Errorf("active=%d all=%d", len(active), len(all))
	}
}

func TestSyncReservationTimes(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	t0 := time.Date(2026, 11, 26, 21, 0, 0, 0, time.Local)
	d.UpsertPrograms(ctx, []model.Program{prog(1, t0, 60, "A"), prog(2, t0.Add(time.Hour), 30, "B")}, t0.Add(-time.Hour))
	ra, _ := d.CreateReservation(ctx, model.Reservation{ProgramKey: model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: 1}, Type: config.BS, Title: "A", Start: t0, End: t0.Add(time.Hour)})
	d.CreateReservation(ctx, model.Reservation{ProgramKey: model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: 2}, Type: config.BS, Title: "B", Start: t0.Add(time.Hour), End: t0.Add(90 * time.Minute)})

	if ch, err := d.SyncReservationTimes(ctx); err != nil || len(ch) != 0 {
		t.Fatalf("no change expected: %v %v", ch, err)
	}
	// 野球延長でAが20分延びた
	d.UpsertPrograms(ctx, []model.Program{prog(1, t0, 80, "A")}, t0)
	ch, err := d.SyncReservationTimes(ctx)
	if err != nil || len(ch) != 1 || ch[0].ID != ra.ID || !ch[0].End.Equal(t0.Add(80*time.Minute)) {
		t.Fatalf("changed = %+v %v", ch, err)
	}
	got, _ := d.GetReservation(ctx, ra.ID)
	if !got.End.Equal(t0.Add(80 * time.Minute)) {
		t.Errorf("stored end = %v", got.End)
	}
}

func TestRecordings(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	r, _ := d.CreateReservation(ctx, model.Reservation{ProgramKey: model.ProgramKey{NetworkID: 4, ServiceID: 101, EventID: 1}, Type: config.BS, Title: "A", Start: time.Now(), End: time.Now().Add(time.Hour)})
	id, err := d.CreateRecording(ctx, model.Recording{ReservationID: r.ID, Path: "/x.ts", Device: "d", StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.FinishRecording(ctx, id, model.StatusDone, 1234, ""); err != nil {
		t.Fatal(err)
	}
	recs, err := d.ListRecordings(ctx, 10)
	if err != nil || len(recs) != 1 || recs[0].Size != 1234 || recs[0].Status != model.StatusDone || recs[0].EndedAt.IsZero() {
		t.Errorf("recs = %+v %v", recs, err)
	}
}

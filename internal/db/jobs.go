package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type EpgJob struct {
	ID        int64
	StartedAt time.Time
	EndedAt   time.Time // zero while running
	Status    string    // running / done / partial (some captures failed) / failed
	Detail    string
}

func (d *DB) StartEpgJob(ctx context.Context, at time.Time) (int64, error) {
	res, err := d.ExecContext(ctx, `INSERT INTO epg_jobs (started_at, status) VALUES (?, 'running')`, at.Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) FinishEpgJob(ctx context.Context, id int64, status, detail string) error {
	_, err := d.ExecContext(ctx, `UPDATE epg_jobs SET ended_at = ?, status = ?, detail = ? WHERE id = ?`,
		d.now().Unix(), status, detail, id)
	return err
}

// LastEpgJob returns the most recent job, or ok=false when none ran yet.
func (d *DB) LastEpgJob(ctx context.Context) (job EpgJob, ok bool, err error) {
	var started int64
	var ended sql.NullInt64
	err = d.QueryRowContext(ctx, `SELECT id, started_at, ended_at, status, detail FROM epg_jobs ORDER BY id DESC LIMIT 1`).
		Scan(&job.ID, &started, &ended, &job.Status, &job.Detail)
	if errors.Is(err, sql.ErrNoRows) {
		return job, false, nil
	}
	if err != nil {
		return job, false, err
	}
	job.StartedAt = time.Unix(started, 0)
	if ended.Valid {
		job.EndedAt = time.Unix(ended.Int64, 0)
	}
	return job, true, nil
}

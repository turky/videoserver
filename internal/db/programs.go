package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"videoserver/internal/model"
)

// UpsertStats summarizes one UpsertPrograms call.
type UpsertStats struct {
	Inserted int
	Updated  int
	Removed  int // 同じ時間帯を新しい番組に置き換えられて消えた番組
	// TimeChanged lists events whose start or end changed (予約の追従に使う).
	TimeChanged []model.ProgramKey
}

func (s *UpsertStats) Add(o UpsertStats) {
	s.Inserted += o.Inserted
	s.Updated += o.Updated
	s.Removed += o.Removed
	s.TimeChanged = append(s.TimeChanged, o.TimeChanged...)
}

// UpsertPrograms stores programs seen at seenAt.
//
// Programs of the same service that overlap a stored program but have a
// different event id and were not seen since seenAt are deleted: the
// broadcaster replaced them (番組の差し替え・時間変更).
// All captures in one EPG job should pass the same seenAt (the job start),
// so programs written by an earlier capture of the same job survive.
func (d *DB) UpsertPrograms(ctx context.Context, ps []model.Program, seenAt time.Time) (UpsertStats, error) {
	var st UpsertStats
	seen := seenAt.Unix()
	err := d.tx(ctx, func(tx *sql.Tx) error {
		for _, p := range ps {
			start, end := p.Start.Unix(), p.End.Unix()
			var oldStart, oldEnd int64
			err := tx.QueryRowContext(ctx, `SELECT start_at, end_at FROM programs WHERE network_id = ? AND service_id = ? AND event_id = ?`,
				p.NetworkID, p.ServiceID, p.EventID).Scan(&oldStart, &oldEnd)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				st.Inserted++
			case err != nil:
				return err
			default:
				st.Updated++
				if oldStart != start || oldEnd != end {
					st.TimeChanged = append(st.TimeChanged, p.ProgramKey)
				}
			}
			ext, _ := json.Marshal(nonNil(p.Extended))
			cats, _ := json.Marshal(nonNil(p.Categories))
			_, err = tx.ExecContext(ctx, `
				INSERT INTO programs (network_id, service_id, event_id, start_at, end_at, title, detail, extended, genre, categories, video, free_ca, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (network_id, service_id, event_id) DO UPDATE SET
					start_at = excluded.start_at, end_at = excluded.end_at, title = excluded.title,
					detail = excluded.detail, extended = excluded.extended, genre = excluded.genre,
					categories = excluded.categories, video = excluded.video, free_ca = excluded.free_ca,
					updated_at = excluded.updated_at`,
				p.NetworkID, p.ServiceID, p.EventID, start, end, p.Title, p.Detail, string(ext), p.Genre, string(cats), p.Video, p.FreeCA, seen)
			if err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `
				DELETE FROM programs
				WHERE network_id = ? AND service_id = ? AND event_id != ?
				  AND start_at < ? AND end_at > ? AND updated_at < ?`,
				p.NetworkID, p.ServiceID, p.EventID, end, start, seen)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			st.Removed += int(n)
		}
		return nil
	})
	return st, err
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// PrunePrograms deletes programs that ended before t.
func (d *DB) PrunePrograms(ctx context.Context, before time.Time) (int, error) {
	res, err := d.ExecContext(ctx, `DELETE FROM programs WHERE end_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// ProgramFilter selects programs overlapping [From, To).
type ProgramFilter struct {
	From, To time.Time
	Services []model.ServiceKey // empty = all
}

// ListPrograms returns programs overlapping the range, ordered by service then start.
func (d *DB) ListPrograms(ctx context.Context, f ProgramFilter) ([]model.Program, error) {
	q := `SELECT network_id, service_id, event_id, start_at, end_at, title, detail, extended, genre, categories, video, free_ca
		FROM programs WHERE start_at < ? AND end_at > ?`
	args := []any{f.To.Unix(), f.From.Unix()}
	if len(f.Services) > 0 {
		q += ` AND (`
		for i, s := range f.Services {
			if i > 0 {
				q += ` OR `
			}
			q += `(network_id = ? AND service_id = ?)`
			args = append(args, s.NetworkID, s.ServiceID)
		}
		q += `)`
	}
	q += ` ORDER BY network_id, service_id, start_at`
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Program
	for rows.Next() {
		p, err := scanProgram(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetProgram returns one program or sql.ErrNoRows.
func (d *DB) GetProgram(ctx context.Context, k model.ProgramKey) (model.Program, error) {
	row := d.QueryRowContext(ctx, `SELECT network_id, service_id, event_id, start_at, end_at, title, detail, extended, genre, categories, video, free_ca
		FROM programs WHERE network_id = ? AND service_id = ? AND event_id = ?`, k.NetworkID, k.ServiceID, k.EventID)
	return scanProgram(row)
}

// ProgramCoverage returns, per service, the end of the last stored program.
func (d *DB) ProgramCoverage(ctx context.Context) (map[model.ServiceKey]time.Time, error) {
	rows, err := d.QueryContext(ctx, `SELECT network_id, service_id, max(end_at) FROM programs GROUP BY network_id, service_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[model.ServiceKey]time.Time{}
	for rows.Next() {
		var k model.ServiceKey
		var end int64
		if err := rows.Scan(&k.NetworkID, &k.ServiceID, &end); err != nil {
			return nil, err
		}
		out[k] = time.Unix(end, 0)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(...any) error }

func scanProgram(r scanner) (model.Program, error) {
	var (
		p          model.Program
		start, end int64
		ext, cats  string
	)
	if err := r.Scan(&p.NetworkID, &p.ServiceID, &p.EventID, &start, &end, &p.Title, &p.Detail, &ext, &p.Genre, &cats, &p.Video, &p.FreeCA); err != nil {
		return p, err
	}
	p.Start, p.End = time.Unix(start, 0), time.Unix(end, 0)
	if err := json.Unmarshal([]byte(ext), &p.Extended); err != nil {
		return p, err
	}
	if err := json.Unmarshal([]byte(cats), &p.Categories); err != nil {
		return p, err
	}
	return p, nil
}

package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"videoserver/internal/model"
)

// ErrAlreadyReserved is returned when the event already has an active reservation.
var ErrAlreadyReserved = errors.New("already reserved")

const reservationCols = `id, type, network_id, service_id, event_id, title, start_at, end_at, status, note, created_at, rule_id, detail`

func scanReservation(r scanner) (model.Reservation, error) {
	var (
		res                 model.Reservation
		start, end, created int64
		rule                sql.NullInt64
	)
	err := r.Scan(&res.ID, &res.Type, &res.NetworkID, &res.ServiceID, &res.EventID, &res.Title,
		&start, &end, &res.Status, &res.Note, &created, &rule, &res.Detail)
	res.RuleID = rule.Int64
	res.Start, res.End, res.CreatedAt = time.Unix(start, 0), time.Unix(end, 0), time.Unix(created, 0)
	return res, err
}

// CreateReservation stores r as scheduled and returns it with its ID.
// r.RuleID links it to the keyword rule that made it (0 = manual).
func (d *DB) CreateReservation(ctx context.Context, r model.Reservation) (model.Reservation, error) {
	now := d.now()
	var rule any
	if r.RuleID != 0 {
		rule = r.RuleID
	}
	res, err := d.ExecContext(ctx, `
		INSERT INTO reservations (type, network_id, service_id, event_id, title, start_at, end_at, status, created_at, updated_at, rule_id, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'scheduled', ?, ?, ?, ?)`,
		r.Type, r.NetworkID, r.ServiceID, r.EventID, r.Title, r.Start.Unix(), r.End.Unix(), now.Unix(), now.Unix(), rule, r.Detail)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return r, ErrAlreadyReserved
		}
		return r, err
	}
	r.ID, _ = res.LastInsertId()
	r.Status = model.StatusScheduled
	r.CreatedAt = time.Unix(now.Unix(), 0)
	return r, nil
}

func (d *DB) GetReservation(ctx context.Context, id int64) (model.Reservation, error) {
	return scanReservation(d.QueryRowContext(ctx, `SELECT `+reservationCols+` FROM reservations WHERE id = ?`, id))
}

type ReservationFilter struct {
	Statuses []model.ReservationStatus // empty = all
	EndAfter time.Time                 // zero = no limit
	Before   time.Time                 // start_at < Before; zero = no limit
}

// ListReservations returns reservations ordered by start time.
func (d *DB) ListReservations(ctx context.Context, f ReservationFilter) ([]model.Reservation, error) {
	q := `SELECT ` + reservationCols + ` FROM reservations WHERE 1=1`
	var args []any
	if len(f.Statuses) > 0 {
		q += ` AND status IN (?` + strings.Repeat(`, ?`, len(f.Statuses)-1) + `)`
		for _, s := range f.Statuses {
			args = append(args, s)
		}
	}
	if !f.EndAfter.IsZero() {
		q += ` AND end_at > ?`
		args = append(args, f.EndAfter.Unix())
	}
	if !f.Before.IsZero() {
		q += ` AND start_at < ?`
		args = append(args, f.Before.Unix())
	}
	q += ` ORDER BY start_at, id`
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Reservation
	for rows.Next() {
		r, err := scanReservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetReservationStatus changes the status of id only if its current status
// is one of from (any when from is empty). It reports whether it changed.
// The guard keeps concurrent actors (scheduler, recorder, user cancel)
// from overwriting each other's outcome.
func (d *DB) SetReservationStatus(ctx context.Context, id int64, to model.ReservationStatus, note string, from ...model.ReservationStatus) (bool, error) {
	q := `UPDATE reservations SET status = ?, note = ?, updated_at = ? WHERE id = ?`
	args := []any{to, note, d.now().Unix(), id}
	if len(from) > 0 {
		q += ` AND status IN (?` + strings.Repeat(`, ?`, len(from)-1) + `)`
		for _, s := range from {
			args = append(args, s)
		}
	}
	res, err := d.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SyncReservationTimes copies the current program start/end into active
// reservations whose program time changed, and returns the changed
// reservations (with the new times).
func (d *DB) SyncReservationTimes(ctx context.Context) ([]model.Reservation, error) {
	var changed []model.Reservation
	err := d.tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT r.id, p.start_at, p.end_at FROM reservations r
			JOIN programs p USING (network_id, service_id, event_id)
			WHERE r.status IN ('scheduled', 'recording')
			  AND (r.start_at != p.start_at OR r.end_at != p.end_at)`)
		if err != nil {
			return err
		}
		type upd struct{ id, start, end int64 }
		var ups []upd
		for rows.Next() {
			var u upd
			if err := rows.Scan(&u.id, &u.start, &u.end); err != nil {
				rows.Close()
				return err
			}
			ups = append(ups, u)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, u := range ups {
			if _, err := tx.ExecContext(ctx, `UPDATE reservations SET start_at = ?, end_at = ?, updated_at = ? WHERE id = ?`,
				u.start, u.end, d.now().Unix(), u.id); err != nil {
				return err
			}
			r, err := scanReservation(tx.QueryRowContext(ctx, `SELECT `+reservationCols+` FROM reservations WHERE id = ?`, u.id))
			if err != nil {
				return err
			}
			changed = append(changed, r)
		}
		return nil
	})
	return changed, err
}

// GetChannelByService returns the channel carrying a service, or sql.ErrNoRows.
func (d *DB) GetChannelByService(ctx context.Context, k model.ServiceKey) (model.Channel, error) {
	var c model.Channel
	err := d.QueryRowContext(ctx, `SELECT id, type, channel, network_id, transport_stream_id, service_id, name, enabled
		FROM channels WHERE network_id = ? AND service_id = ?`, k.NetworkID, k.ServiceID).
		Scan(&c.ID, &c.Type, &c.Channel, &c.NetworkID, &c.TransportStreamID, &c.ServiceID, &c.Name, &c.Enabled)
	return c, err
}

// --- recordings ---

func (d *DB) CreateRecording(ctx context.Context, rec model.Recording) (int64, error) {
	res, err := d.ExecContext(ctx, `INSERT INTO recordings (reservation_id, path, device, started_at, status) VALUES (?, ?, ?, ?, 'recording')`,
		rec.ReservationID, rec.Path, rec.Device, rec.StartedAt.Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) FinishRecording(ctx context.Context, id int64, status model.ReservationStatus, size int64, errMsg string) error {
	_, err := d.ExecContext(ctx, `UPDATE recordings SET ended_at = ?, status = ?, size = ?, error = ? WHERE id = ?`,
		d.now().Unix(), status, size, errMsg, id)
	return err
}

const recordingCols = `id, reservation_id, path, device, started_at, ended_at, size, status, error,
	encode_status, encode_path, encode_size, encode_error, encoded_at`

func scanRecording(sc interface{ Scan(...any) error }) (model.Recording, error) {
	var (
		r              model.Recording
		started        int64
		ended, encoded sql.NullInt64
	)
	err := sc.Scan(&r.ID, &r.ReservationID, &r.Path, &r.Device, &started, &ended, &r.Size, &r.Status, &r.Error,
		&r.Encode.Status, &r.Encode.Path, &r.Encode.Size, &r.Encode.Error, &encoded)
	r.StartedAt = time.Unix(started, 0)
	if ended.Valid {
		r.EndedAt = time.Unix(ended.Int64, 0)
	}
	if encoded.Valid {
		r.Encode.EncodedAt = time.Unix(encoded.Int64, 0)
	}
	return r, err
}

func (d *DB) queryRecordings(ctx context.Context, where string, args ...any) ([]model.Recording, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+recordingCols+` FROM recordings `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Recording
	for rows.Next() {
		r, err := scanRecording(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListRecordings returns recordings, newest first.
func (d *DB) ListRecordings(ctx context.Context, limit int) ([]model.Recording, error) {
	return d.queryRecordings(ctx, `ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
}

// ListRecordingsByEncodeStatus returns recordings whose encode is in one of statuses, oldest request first.
func (d *DB) ListRecordingsByEncodeStatus(ctx context.Context, statuses ...model.EncodeStatus) ([]model.Recording, error) {
	where, args := inClause("encode_status", statuses)
	return d.queryRecordings(ctx, `WHERE `+where+` ORDER BY id`, args...)
}

// SetEncode updates the encode state of a recording. When from is given the
// update only happens if the current status is one of them (it reports whether it did).
func (d *DB) SetEncode(ctx context.Context, id int64, e model.Encode, from ...model.EncodeStatus) (bool, error) {
	var encoded any
	if !e.EncodedAt.IsZero() {
		encoded = e.EncodedAt.Unix()
	}
	q := `UPDATE recordings SET encode_status = ?, encode_path = ?, encode_size = ?, encode_error = ?, encoded_at = ? WHERE id = ?`
	args := []any{e.Status, e.Path, e.Size, e.Error, encoded, id}
	if len(from) > 0 {
		where, a := inClause("encode_status", from)
		q += ` AND ` + where
		args = append(args, a...)
	}
	res, err := d.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DeleteRecording removes the recording row (not the files).
func (d *DB) DeleteRecording(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `DELETE FROM recordings WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func inClause[T any](col string, vals []T) (string, []any) {
	ph := make([]string, len(vals))
	args := make([]any, len(vals))
	for i, v := range vals {
		ph[i], args[i] = "?", v
	}
	return col + ` IN (` + strings.Join(ph, ",") + `)`, args
}

// FailStaleRecordings marks recordings left in "recording" (by a crashed
// process) as failed.
func (d *DB) FailStaleRecordings(ctx context.Context) error {
	_, err := d.ExecContext(ctx, `UPDATE recordings SET status = 'failed', error = 'interrupted: server restarted', ended_at = ?
		WHERE status = 'recording'`, d.now().Unix())
	return err
}

// GetRecording returns one recording or sql.ErrNoRows.
func (d *DB) GetRecording(ctx context.Context, id int64) (model.Recording, error) {
	return scanRecording(d.QueryRowContext(ctx, `SELECT `+recordingCols+` FROM recordings WHERE id = ?`, id))
}

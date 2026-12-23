package db

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"videoserver/internal/model"
)

const ruleCols = `id, name, keyword, tags, genre, type, extended, enabled, created_at, updated_at`

func scanRule(r scanner) (model.KeywordRule, error) {
	var (
		k                model.KeywordRule
		tags             string
		created, updated int64
	)
	err := r.Scan(&k.ID, &k.Name, &k.Keyword, &tags, &k.Genre, &k.Type, &k.Extended, &k.Enabled, &created, &updated)
	k.Tags = splitTags(tags)
	k.CreatedAt, k.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return k, err
}

func splitTags(s string) []string {
	out := []string{}
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// CreateRule stores a keyword rule and returns it with its ID.
func (d *DB) CreateRule(ctx context.Context, k model.KeywordRule) (model.KeywordRule, error) {
	now := d.now().Unix()
	res, err := d.ExecContext(ctx, `
		INSERT INTO keyword_rules (name, keyword, tags, genre, type, extended, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		k.Name, k.Keyword, strings.Join(k.Tags, ","), k.Genre, k.Type, k.Extended, k.Enabled, now, now)
	if err != nil {
		return k, err
	}
	id, _ := res.LastInsertId()
	return d.GetRule(ctx, id)
}

// UpdateRule replaces the condition and settings of rule k.ID (sql.ErrNoRows if missing).
func (d *DB) UpdateRule(ctx context.Context, k model.KeywordRule) (model.KeywordRule, error) {
	res, err := d.ExecContext(ctx, `
		UPDATE keyword_rules SET name = ?, keyword = ?, tags = ?, genre = ?, type = ?, extended = ?, enabled = ?, updated_at = ?
		WHERE id = ?`,
		k.Name, k.Keyword, strings.Join(k.Tags, ","), k.Genre, k.Type, k.Extended, k.Enabled, d.now().Unix(), k.ID)
	if err != nil {
		return k, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return k, sql.ErrNoRows
	}
	return d.GetRule(ctx, k.ID)
}

// GetRule returns one rule or sql.ErrNoRows.
func (d *DB) GetRule(ctx context.Context, id int64) (model.KeywordRule, error) {
	return scanRule(d.QueryRowContext(ctx, `SELECT `+ruleCols+` FROM keyword_rules WHERE id = ?`, id))
}

// ListRules returns the rules in creation order.
func (d *DB) ListRules(ctx context.Context) ([]model.KeywordRule, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+ruleCols+` FROM keyword_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.KeywordRule
	for rows.Next() {
		k, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// DeleteRule removes a rule (sql.ErrNoRows if missing). Its reservations
// stay, as manual ones (rule_id becomes NULL).
func (d *DB) DeleteRule(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `DELETE FROM keyword_rules WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ReservedEvents returns every program that has a reservation in any
// status (including done and cancelled), so that keyword rules do not
// reserve a program again after it was recorded or cancelled by the user.
func (d *DB) ReservedEvents(ctx context.Context, endAfter time.Time) (map[model.ProgramKey]bool, error) {
	rows, err := d.QueryContext(ctx, `SELECT network_id, service_id, event_id FROM reservations WHERE end_at > ?`, endAfter.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[model.ProgramKey]bool{}
	for rows.Next() {
		var k model.ProgramKey
		if err := rows.Scan(&k.NetworkID, &k.ServiceID, &k.EventID); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// DeleteUnstartedReservation removes a scheduled reservation that never
// recorded anything (a keyword rule withdrawing its own reservation).
// It reports whether the row was deleted.
func (d *DB) DeleteUnstartedReservation(ctx context.Context, id int64) (bool, error) {
	res, err := d.ExecContext(ctx, `DELETE FROM reservations WHERE id = ? AND status = 'scheduled'
		AND NOT EXISTS (SELECT 1 FROM recordings WHERE reservation_id = reservations.id)`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

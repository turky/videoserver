package db

import (
	"context"
	"database/sql"

	"videoserver/internal/config"
	"videoserver/internal/model"
)

// UpsertChannels inserts new services and refreshes existing ones (by
// network_id + service_id). The enabled flag of existing rows is kept.
// It returns the channels that were newly added.
func (d *DB) UpsertChannels(ctx context.Context, chs []model.Channel) ([]model.Channel, error) {
	var added []model.Channel
	now := d.now().Unix()
	err := d.tx(ctx, func(tx *sql.Tx) error {
		for _, c := range chs {
			var exists int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM channels WHERE network_id = ? AND service_id = ?`,
				c.NetworkID, c.ServiceID).Scan(&exists); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `
				INSERT INTO channels (type, channel, network_id, transport_stream_id, service_id, name, enabled, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)
				ON CONFLICT (network_id, service_id) DO UPDATE SET
					type = excluded.type, channel = excluded.channel,
					transport_stream_id = excluded.transport_stream_id,
					name = excluded.name, updated_at = excluded.updated_at`,
				c.Type, c.Channel, c.NetworkID, c.TransportStreamID, c.ServiceID, c.Name, now, now)
			if err != nil {
				return err
			}
			if exists == 0 {
				added = append(added, c)
			}
		}
		return nil
	})
	return added, err
}

// ListChannels returns channels ordered for display. bt "" means all types.
func (d *DB) ListChannels(ctx context.Context, bt config.BroadcastType, onlyEnabled bool) ([]model.Channel, error) {
	q := `SELECT id, type, channel, network_id, transport_stream_id, service_id, name, enabled FROM channels WHERE 1=1`
	var args []any
	if bt != "" {
		q += ` AND type = ?`
		args = append(args, bt)
	}
	if onlyEnabled {
		q += ` AND enabled = 1`
	}
	q += ` ORDER BY CASE type WHEN 'GR' THEN 0 WHEN 'BS' THEN 1 ELSE 2 END,
		position = 0, position,
		CASE type WHEN 'GR' THEN CAST(channel AS INTEGER) ELSE 0 END, service_id`
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Channel
	for rows.Next() {
		var c model.Channel
		if err := rows.Scan(&c.ID, &c.Type, &c.Channel, &c.NetworkID, &c.TransportStreamID, &c.ServiceID, &c.Name, &c.Enabled); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetChannelOrder sets the display order: ids[0] comes first. Channels not
// in ids keep their position.
func (d *DB) SetChannelOrder(ctx context.Context, ids []int64) error {
	now := d.now().Unix()
	return d.tx(ctx, func(tx *sql.Tx) error {
		for i, id := range ids {
			res, err := tx.ExecContext(ctx, `UPDATE channels SET position = ?, updated_at = ? WHERE id = ?`, i+1, now, id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return sql.ErrNoRows
			}
		}
		return nil
	})
}

// SetChannelEnabled toggles whether a channel is shown and collected.
func (d *DB) SetChannelEnabled(ctx context.Context, id int64, enabled bool) error {
	res, err := d.ExecContext(ctx, `UPDATE channels SET enabled = ?, updated_at = ? WHERE id = ?`, enabled, d.now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

package database

import (
	"context"
	"time"
)

// TrafficPoint is an interval ending at Timestamp. Rates are bits per second
// relative to the host interface, including valid intervals with zero traffic.
type TrafficPoint struct {
	Timestamp  time.Time `json:"timestamp"`
	IntervalMS int64     `json:"interval_ms"`
	RXBPS      float64   `json:"rx_bps"`
	TXBPS      float64   `json:"tx_bps"`
}

// SaveTraffic persists a scheduled poll as one transaction for all ports.
func (s *Store) SaveTraffic(points map[string]TrafficPoint) error {
	if len(points) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO port_traffic
		(interface_name, end_ms, interval_ms, rx_bps, tx_bps) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for name, p := range points {
		if _, err := stmt.Exec(name, p.Timestamp.UnixMilli(), p.IntervalMS, p.RXBPS, p.TXBPS); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TrafficHistory returns a single port's intervals ending in [since, until],
// oldest first. A day can span at most 1,441 distinct UTC minute buckets.
func (s *Store) TrafficHistory(ctx context.Context, name string, since, until time.Time) ([]TrafficPoint, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT end_ms, interval_ms, rx_bps, tx_bps
		FROM port_traffic WHERE interface_name = ? AND end_ms BETWEEN ? AND ?
		ORDER BY end_ms LIMIT 1441`, name, since.UnixMilli(), until.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	points := []TrafficPoint{}
	for rows.Next() {
		var p TrafficPoint
		var ms int64
		if err := rows.Scan(&ms, &p.IntervalMS, &p.RXBPS, &p.TXBPS); err != nil {
			return nil, err
		}
		p.Timestamp = time.UnixMilli(ms).UTC()
		points = append(points, p)
	}
	return points, rows.Err()
}

// DeleteOldTraffic removes port intervals ending before the cutoff.
func (s *Store) DeleteOldTraffic(olderThan time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM port_traffic WHERE end_ms < ?`, olderThan.UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

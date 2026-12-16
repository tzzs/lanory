package database

import (
	"context"
	"time"
)

// AgentReport identifies the last successful push, using the hub's clock.
type AgentReport struct {
	Name       string    `json:"name"`
	ReceivedAt time.Time `json:"received_at"`
}

// SaveAgentSnapshot atomically replaces just one site's report.
func (s *Store) SaveAgentSnapshot(ctx context.Context, name string, data []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_snapshots(name, received_at, payload)
 VALUES (?, ?, ?) ON CONFLICT(name) DO UPDATE SET received_at=excluded.received_at, payload=excluded.payload`, name, Now().Unix(), data)
	return err
}

// AgentReports lists sites without reading their potentially large snapshots.
func (s *Store) AgentReports(ctx context.Context) ([]AgentReport, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name,received_at FROM agent_snapshots ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reports := []AgentReport{}
	for rows.Next() {
		var report AgentReport
		var at int64
		if err := rows.Scan(&report.Name, &at); err != nil {
			return nil, err
		}
		report.ReceivedAt = time.Unix(at, 0).UTC()
		reports = append(reports, report)
	}
	return reports, rows.Err()
}

// AgentSnapshot returns one remote graph, or sql.ErrNoRows.
func (s *Store) AgentSnapshot(ctx context.Context, name string) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, "SELECT payload FROM agent_snapshots WHERE name=?", name).Scan(&data)
	return data, err
}

// DeleteAgentSnapshot forgets a report without changing the agent's authorization.
func (s *Store) DeleteAgentSnapshot(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM agent_snapshots WHERE name=?", name)
	return err
}

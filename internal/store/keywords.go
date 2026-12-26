package store

import (
	"context"

	"fbwatch/internal/keyword"
)

// EnabledKeywords 回傳要比對的主題。每輪重讀，改表即時生效。
func (s *Store) EnabledKeywords(ctx context.Context) ([]keyword.Rule, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT label, line, priority, patterns, summon FROM keywords WHERE enabled ORDER BY priority, label`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []keyword.Rule
	for rows.Next() {
		var label, line string
		var priority int
		var patterns []string
		var summon bool
		if err := rows.Scan(&label, &line, &priority, &patterns, &summon); err != nil {
			return nil, err
		}
		r := keyword.NewRule(label, line, priority, patterns)
		r.Summon = summon
		out = append(out, r)
	}
	return out, rows.Err()
}

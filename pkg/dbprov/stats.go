package dbprov

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/appit-platform/appit/pkg/models"
)

// Stats reports a project database's size, connections and largest tables
// (`appit db info`, D59). It reads catalog views only, never table data.
func (p *Provisioner) Stats(ctx context.Context, projectID string) (*models.DatabaseStats, error) {
	name, err := Name(projectID)
	if err != nil {
		return nil, err
	}
	admin, adminURL, err := p.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer admin.Close(ctx)
	var s models.DatabaseStats
	err = admin.QueryRow(ctx, `SELECT pg_database_size(d.datname),
		(SELECT count(*) FROM pg_stat_activity a WHERE a.datname = d.datname),
		(SELECT rolconnlimit FROM pg_roles WHERE rolname = $1)
		FROM pg_database d WHERE d.datname = $1`, name).Scan(&s.SizeBytes, &s.Connections, &s.ConnectionLimit)
	if err != nil {
		return nil, fmt.Errorf("database statistics: %w", err)
	}
	conn, err := p.connectTo(ctx, adminURL, name)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_user_tables`).Scan(&s.Tables); err != nil {
		return nil, fmt.Errorf("count tables: %w", err)
	}
	// reltuples is the planner's row estimate, kept by ANALYZE and autovacuum
	// (-1 before the first); live-tuple counters can lag in other sessions.
	rows, err := conn.Query(ctx, `SELECT s.schemaname || '.' || s.relname, pg_total_relation_size(s.relid),
		GREATEST(c.reltuples, 0)::bigint
		FROM pg_stat_user_tables s JOIN pg_class c ON c.oid = s.relid ORDER BY 2 DESC, 1 LIMIT 5`)
	if err != nil {
		return nil, fmt.Errorf("largest tables: %w", err)
	}
	s.Largest, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (models.TableStats, error) {
		var t models.TableStats
		err := r.Scan(&t.Name, &t.SizeBytes, &t.Rows)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("largest tables: %w", err)
	}
	return &s, nil
}

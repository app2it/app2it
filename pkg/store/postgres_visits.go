package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

func (s *Postgres) RecordAppVisit(ctx context.Context, projectID, userID string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO app_visits (project_id, day, user_id) VALUES ($1, $2::date, $3)
		ON CONFLICT DO NOTHING`, projectID, utcDay(at).Format("2006-01-02"), userID)
	return mapErr(err)
}

func (s *Postgres) AppVisitCounts(ctx context.Context, projectID string, from, to time.Time) ([]DayCount, int, error) {
	f, t := utcDay(from).Format("2006-01-02"), utcDayCeil(to).Format("2006-01-02")
	rows, err := s.pool.Query(ctx, `SELECT day, count(*) FROM app_visits
		WHERE project_id = $1 AND day >= $2::date AND day < $3::date GROUP BY day ORDER BY day`, projectID, f, t)
	if err != nil {
		return nil, 0, err
	}
	counts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DayCount, error) {
		var c DayCount
		if err := row.Scan(&c.Day, &c.People); err != nil {
			return c, err
		}
		c.Day = utcDay(c.Day)
		return c, nil
	})
	if err != nil {
		return nil, 0, err
	}
	var distinct int
	err = s.pool.QueryRow(ctx, `SELECT count(DISTINCT user_id) FROM app_visits
		WHERE project_id = $1 AND day >= $2::date AND day < $3::date`, projectID, f, t).Scan(&distinct)
	return counts, distinct, err
}

func (s *Postgres) PruneAppVisits(ctx context.Context, before time.Time) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM app_visits WHERE day < $1::date`, utcDay(before).Format("2006-01-02"))
	return err
}

func (s *Postgres) AppVisitDistinct(ctx context.Context, projectIDs []string, from, to time.Time) (int, error) {
	if len(projectIDs) == 0 {
		return 0, nil
	}
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT user_id) FROM app_visits
		WHERE project_id = ANY($1) AND day >= $2::date AND day < $3::date`,
		projectIDs, utcDay(from).Format("2006-01-02"), utcDayCeil(to).Format("2006-01-02")).Scan(&n)
	return n, err
}

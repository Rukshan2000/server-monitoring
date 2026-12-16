package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	rawTables     = []string{"host_samples", "disk_samples", "net_samples", "endpoint_results"}
	minuteTables  = []string{"metric_rollups_1m"}
	monthlyTables = []string{"metric_rollups_1h", "endpoint_rollups_1h"} // long retention, so fewer partitions
)

func isMonthly(table string) bool { return strings.HasSuffix(table, "_1h") }

// bounds returns the partition of table that holds t.
func bounds(table string, t time.Time) (name string, from, to time.Time) {
	t = t.UTC()
	if isMonthly(table) {
		from = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
		return table + "_" + from.Format("200601"), from, from.AddDate(0, 1, 0)
	}
	from = t.Truncate(24 * time.Hour)
	return table + "_" + from.Format("20060102"), from, from.AddDate(0, 0, 1)
}

// ensurePartitions creates the partitions of tables holding ts. Callers bound ts, so the number is bounded.
func (a *API) ensurePartitions(ctx context.Context, ts time.Time, tables []string) error {
	for _, table := range tables {
		name, from, to := bounds(table, ts)
		if _, ok := a.partitions.Load(name); ok {
			continue
		}
		err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(727003)`); err != nil {
				return err
			}
			// Only constants and formatted times are interpolated: DDL takes no parameters.
			_, err := tx.Exec(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
				name, table, from.Format(time.RFC3339), to.Format(time.RFC3339)))
			return err
		})
		if err != nil {
			return err
		}
		a.partitions.Store(name, true)
	}
	return nil
}

// Retain drops partitions wholly older than the configured retention, and other expired rows.
func (a *API) Retain(ctx context.Context, now time.Time) error {
	var rawHours, minuteDays, hourDays int
	if err := a.DB.QueryRow(ctx, `SELECT raw_hours, rollup_1m_days, rollup_1h_days FROM settings`).Scan(&rawHours, &minuteDays, &hourDays); err != nil {
		return err
	}
	for _, group := range []struct {
		tables []string
		keep   time.Duration
	}{
		{rawTables, time.Duration(rawHours) * time.Hour},
		{minuteTables, time.Duration(minuteDays) * 24 * time.Hour},
		{monthlyTables, time.Duration(hourDays) * 24 * time.Hour},
	} {
		for _, table := range group.tables {
			rows, _ := a.DB.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
				WHERE i.inhparent = $1::regclass`, table)
			names, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			for _, name := range names {
				layout := "20060102"
				if isMonthly(table) {
					layout = "200601"
				}
				start, err := time.Parse(layout, strings.TrimPrefix(name, table+"_"))
				if err != nil {
					continue // not one of ours
				}
				if _, _, end := bounds(table, start); end.Before(now.Add(-group.keep)) {
					if _, err := a.DB.Exec(ctx, `DROP TABLE IF EXISTS `+pgx.Identifier{name}.Sanitize()); err != nil {
						return err
					}
					a.partitions.Delete(name)
				}
			}
		}
	}
	_, err := a.DB.Exec(ctx, `DELETE FROM alert_events WHERE resolved_at < now() - make_interval(days => $1)`, hourDays)
	if err == nil {
		_, err = a.DB.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now()`)
	}
	return err
}

// Rollup aggregates everything ingested since the last run, including late (queued) samples.
func (a *API) Rollup(ctx context.Context) error {
	rows, _ := a.DB.Query(ctx, `SELECT server_id FROM rollup_dirty`)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := a.rollupServer(ctx, id); err != nil {
			return err
		}
	}
	return a.rollupEndpoints(ctx)
}

func (a *API) rollupServer(ctx context.Context, id int64) error {
	var since time.Time
	if err := a.DB.QueryRow(ctx, `SELECT since FROM rollup_dirty WHERE server_id = $1`, id).Scan(&since); err != nil {
		return err
	}
	for t := since.UTC().Truncate(24 * time.Hour); !t.After(time.Now().Add(maxSkew)); t = t.Add(24 * time.Hour) {
		if err := a.ensurePartitions(ctx, t, append(minuteTables, monthlyTables...)); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		// Deleting first makes a concurrent ingest wait, then mark the server dirty again.
		if err := tx.QueryRow(ctx, `DELETE FROM rollup_dirty WHERE server_id = $1 RETURNING since`, id).Scan(&since); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO metric_rollups_1m
			SELECT server_id, metric, series, date_trunc('minute', ts, 'UTC'), avg(value), min(value), max(value), count(value)
			FROM metric_points WHERE server_id = $1 AND ts >= date_trunc('minute', $2::timestamptz, 'UTC')
			GROUP BY 1, 2, 3, 4 HAVING count(value) > 0
			ON CONFLICT (server_id, metric, series, ts) DO UPDATE SET avg = excluded.avg, min = excluded.min, max = excluded.max, samples = excluded.samples`,
			id, since); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO metric_rollups_1h
			SELECT server_id, metric, series, date_trunc('hour', ts, 'UTC'), sum(avg * samples) / sum(samples), min(min), max(max), sum(samples)
			FROM metric_rollups_1m WHERE server_id = $1 AND ts >= date_trunc('hour', $2::timestamptz, 'UTC')
			GROUP BY 1, 2, 3, 4
			ON CONFLICT (server_id, metric, series, ts) DO UPDATE SET avg = excluded.avg, min = excluded.min, max = excluded.max, samples = excluded.samples`,
			id, since)
		return err
	})
}

func (a *API) rollupEndpoints(ctx context.Context) error {
	since := time.Now().Add(-time.Hour).Truncate(time.Hour)
	for _, t := range []time.Time{since, time.Now()} {
		if err := a.ensurePartitions(ctx, t, monthlyTables); err != nil {
			return err
		}
	}
	_, err := a.DB.Exec(ctx, `INSERT INTO endpoint_rollups_1h
		SELECT monitor_id, date_trunc('hour', ts, 'UTC'), count(*), count(*) FILTER (WHERE up), avg(response_ms), max(response_ms)
		FROM endpoint_results WHERE ts >= $1 GROUP BY 1, 2
		ON CONFLICT (monitor_id, ts) DO UPDATE SET checks = excluded.checks, up_checks = excluded.up_checks,
			avg_response_ms = excluded.avg_response_ms, max_response_ms = excluded.max_response_ms`, since)
	return err
}

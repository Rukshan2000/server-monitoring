package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type rule struct {
	ID              int64
	Name, Metric    string
	ServerID        *int64
	GroupID         *int64
	Comparator      string
	Threshold       float64
	ForSeconds      int
	IntervalSeconds int
	Severity        string
}

// reading is the current value of a rule's metric for one server and series.
type reading struct {
	Server *int64
	Series string
	Value  float64
}

type alertKey struct {
	rule, server int64
	series       string
}

type engine struct {
	lastRun map[int64]time.Time
	pending map[alertKey]time.Time // condition true since; reset on restart, delaying alerts by at most for_seconds
}

func breaches(v float64, comparator string, threshold float64) bool {
	switch comparator {
	case ">":
		return v > threshold
	case ">=":
		return v >= threshold
	case "<":
		return v < threshold
	case "<=":
		return v <= threshold
	}
	return v == threshold
}

// readings returns the values to compare. Sources with no recent data return nothing,
// which leaves open alerts open.
func (a *API) readings(ctx context.Context, ru rule) ([]reading, error) {
	scope := ` AND ($1::bigint IS NULL OR s.id = $1) AND ($2::bigint IS NULL OR s.group_id = $2)`
	var sql string
	args := []any{ru.ServerID, ru.GroupID}
	switch {
	case ru.Metric == "server.heartbeat_age":
		sql = `SELECT s.id, '', extract(epoch FROM now() - s.last_heartbeat_at)::float8 FROM servers s WHERE s.last_heartbeat_at IS NOT NULL` + scope
	case ru.Metric == "service.active":
		sql = `SELECT s.id, m.unit, (t.active_state IN ('active', 'reloading'))::int::float8
			FROM service_status t JOIN service_monitors m ON m.id = t.monitor_id JOIN servers s ON s.id = m.server_id
			WHERE t.ts > now() - interval '5 minutes'` + scope
	case strings.HasPrefix(ru.Metric, "endpoint."):
		column := map[string]string{"endpoint.up": "up::int::float8", "endpoint.response_time": "response_ms::float8",
			"endpoint.cert_days": "(extract(epoch FROM cert_expires_at - now()) / 86400)::float8"}[ru.Metric]
		sql = `SELECT m.server_id, m.name, r.v FROM endpoint_monitors m
			LEFT JOIN servers s ON s.id = m.server_id
			CROSS JOIN LATERAL (SELECT ` + column + ` AS v FROM endpoint_results WHERE monitor_id = m.id
				AND ts > now() - make_interval(secs => 2 * m.interval_seconds + 60) ORDER BY ts DESC LIMIT 1) r
			WHERE m.enabled AND NOT m.known_down AND r.v IS NOT NULL` + scope
	default:
		// "Continuously over the threshold" means even the best value since the last look breaches it.
		agg := "(array_agg(value ORDER BY ts DESC))[1]"
		if ru.ForSeconds > 0 && strings.HasPrefix(ru.Comparator, ">") {
			agg = "min(value)"
		} else if ru.ForSeconds > 0 && strings.HasPrefix(ru.Comparator, "<") {
			agg = "max(value)"
		}
		sql = `SELECT s.id, p.series, ` + agg + `::float8 FROM metric_points p JOIN servers s ON s.id = p.server_id
			WHERE p.metric = $3 AND p.ts > now() - make_interval(secs => $4) AND p.value IS NOT NULL` + scope + ` GROUP BY 1, 2`
		args = append(args, ru.Metric, max(ru.IntervalSeconds, 60))
	}
	rows, _ := a.DB.Query(ctx, sql, args...)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[reading])
}

// Evaluate runs every due rule, opening and resolving alerts.
func (a *API) Evaluate(ctx context.Context, now time.Time) error {
	if a.alerts.pending == nil {
		a.alerts = engine{lastRun: map[int64]time.Time{}, pending: map[alertKey]time.Time{}}
	}
	// Alerts of removed or disabled rules close quietly.
	if _, err := a.DB.Exec(ctx, `UPDATE alert_events e SET resolved_at = now() WHERE resolved_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM alert_rules r WHERE r.id = e.rule_id AND r.enabled)`); err != nil {
		return err
	}
	rows, _ := a.DB.Query(ctx, `SELECT id, name, metric, server_id, group_id, comparator, threshold, for_seconds, interval_seconds, severity
		FROM alert_rules WHERE enabled`)
	rules, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rule])
	if err != nil {
		return err
	}
	var errs []error
	for _, ru := range rules {
		if now.Sub(a.alerts.lastRun[ru.ID]) < time.Duration(ru.IntervalSeconds)*time.Second {
			continue
		}
		a.alerts.lastRun[ru.ID] = now
		values, err := a.readings(ctx, ru)
		if err != nil {
			errs = append(errs, fmt.Errorf("rule %d: %w", ru.ID, err))
			continue
		}
		for _, v := range values {
			key := alertKey{rule: ru.ID, series: v.Series}
			if v.Server != nil {
				key.server = *v.Server
			}
			if !breaches(v.Value, ru.Comparator, ru.Threshold) {
				delete(a.alerts.pending, key)
				if err := a.resolve(ctx, ru, v); err != nil {
					errs = append(errs, err)
				}
				continue
			}
			since, ok := a.alerts.pending[key]
			if !ok {
				since = now
				a.alerts.pending[key] = since
			}
			if now.Sub(since) >= time.Duration(ru.ForSeconds)*time.Second {
				if err := a.open(ctx, ru, v); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	errs = append(errs, a.unsuppress(ctx))
	return errors.Join(errs...)
}

const inMaintenance = `EXISTS (SELECT 1 FROM maintenance_windows w WHERE now() BETWEEN w.starts_at AND w.ends_at
	AND (w.server_id IS NULL OR w.server_id = %[1]s) AND (w.group_id IS NULL OR w.group_id = (SELECT group_id FROM servers WHERE id = %[1]s)))`

const queueFiring = `INSERT INTO alert_notifications (event_id, channel_id, kind)
	SELECT $1, id, 'firing' FROM notification_channels WHERE enabled AND (min_severity = 'warning' OR $2 = 'critical')
	ON CONFLICT DO NOTHING`

// open records a firing alert once; the unique index on open alerts deduplicates.
func (a *API) open(ctx context.Context, ru rule, v reading) error {
	summary := fmt.Sprintf("%s: %s %s %s (now %s)", ru.Name, ru.Metric, ru.Comparator, number(ru.Threshold), number(v.Value))
	if v.Series != "" {
		summary += " on " + v.Series
	}
	opened := false
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var id int64
		var suppressed bool
		err := tx.QueryRow(ctx, `INSERT INTO alert_events (rule_id, server_id, series, severity, summary, value, suppressed)
			VALUES ($1, $2, $3, $4, $5, $6, `+fmt.Sprintf(inMaintenance, "$2::bigint")+`)
			ON CONFLICT DO NOTHING RETURNING id, suppressed`,
			ru.ID, v.Server, v.Series, ru.Severity, summary, v.Value).Scan(&id, &suppressed)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // already open
		}
		if err != nil {
			return err
		}
		opened = true
		if !suppressed {
			_, err = tx.Exec(ctx, queueFiring, id, ru.Severity)
		}
		return err
	})
	if opened && err == nil {
		slog.Info("alert opened", "summary", summary)
		a.publish(v.Server)
	}
	return err
}

func (a *API) publish(server *int64) {
	var id int64
	if server != nil {
		id = *server
	}
	a.hub.publish("alert", id)
}

// resolve closes the open alert and tells the channels that heard about it.
func (a *API) resolve(ctx context.Context, ru rule, v reading) error {
	tag, err := a.DB.Exec(ctx, `WITH done AS (
			UPDATE alert_events SET resolved_at = now() WHERE rule_id = $1 AND server_id IS NOT DISTINCT FROM $2 AND series = $3 AND resolved_at IS NULL
			RETURNING id),
		queued AS (INSERT INTO alert_notifications (event_id, channel_id, kind)
			SELECT n.event_id, n.channel_id, 'recovery' FROM alert_notifications n JOIN done ON done.id = n.event_id WHERE n.kind = 'firing'
			ON CONFLICT DO NOTHING)
		SELECT 1 FROM done`, ru.ID, v.Server, v.Series)
	if err == nil && tag.RowsAffected() > 0 {
		a.publish(v.Server)
	}
	return err
}

// unsuppress notifies about alerts still firing after their maintenance window ended.
func (a *API) unsuppress(ctx context.Context) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		rows, _ := tx.Query(ctx, `UPDATE alert_events e SET suppressed = false
			WHERE resolved_at IS NULL AND suppressed AND NOT `+fmt.Sprintf(inMaintenance, "e.server_id")+` RETURNING id, severity`)
		type event struct {
			ID       int64
			Severity string
		}
		events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[event])
		for _, e := range events {
			if err == nil {
				_, err = tx.Exec(ctx, queueFiring, e.ID, e.Severity)
			}
		}
		return err
	})
}

func number(v float64) string { return strconv.FormatFloat(v, 'f', -1, 32) }

// HTTP --------------------------------------------------------------------------

// listAlerts takes state=open|resolved|all, server and before (id) for paging.
func (a *API) listAlerts(w http.ResponseWriter, r *http.Request, _ user) {
	q := r.URL.Query()
	server, _ := strconv.ParseInt(q.Get("server"), 10, 64)
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	a.queryJSON(w, r, `SELECT e.id, e.server_id, s.name AS server, e.series, e.severity, e.summary, e.value, e.started_at, e.resolved_at,
			e.acknowledged_at, u.email AS acknowledged_by, e.assigned_to, x.email AS assignee, e.suppressed
		FROM alert_events e LEFT JOIN servers s ON s.id = e.server_id
		LEFT JOIN users u ON u.id = e.acknowledged_by LEFT JOIN users x ON x.id = e.assigned_to
		WHERE ($1 = 'all' OR ($1 = 'resolved') = (e.resolved_at IS NOT NULL)) AND ($2 = 0 OR e.server_id = $2) AND ($3 = 0 OR e.id < $3)
		ORDER BY e.id DESC LIMIT 100`, q.Get("state"), server, before)
}

func (a *API) acknowledgeAlert(w http.ResponseWriter, r *http.Request, u user) {
	a.change(w, r, u, "alert.acknowledge", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		return "alert " + r.PathValue("id"), nil, affected(tx.Exec(ctx,
			`UPDATE alert_events SET acknowledged_at = now(), acknowledged_by = $2 WHERE id = $1 AND acknowledged_at IS NULL`, id, u.ID))
	})
}

func (a *API) assignAlert(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		UserID *int64 `json:"user_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	a.change(w, r, u, "alert.assign", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		return "alert " + r.PathValue("id"), nil, affected(tx.Exec(ctx, `UPDATE alert_events SET assigned_to = $2 WHERE id = $1`, id, in.UserID))
	})
}

func (a *API) assignees(w http.ResponseWriter, r *http.Request, actor user) {
	a.queryJSON(w, r, `SELECT id, email FROM users WHERE NOT disabled AND role <> 'viewer' AND ($1 OR NOT hidden) ORDER BY email`, isSuper(actor))
}

func (a *API) listRules(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT * FROM alert_rules ORDER BY name, id`)
}

func (a *API) listMetrics(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT key, unit FROM metric_definitions ORDER BY key`)
}

// saveRule creates a rule, or replaces it when the path has an id.
func (a *API) saveRule(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Name       string
		Metric     string
		ServerID   *int64 `json:"server_id"`
		GroupID    *int64 `json:"group_id"`
		Comparator string
		Threshold  float64
		For        int `json:"for_seconds"`
		Interval   int `json:"interval_seconds"`
		Severity   string
		Enabled    bool
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name == "" || len(in.Name) > 100 || in.For > 86400 || in.Interval > 3600 {
		fail(w, http.StatusBadRequest, "check the name, duration and interval")
		return
	}
	a.change(w, r, u, "rule.save", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		args := []any{in.Name, in.Metric, in.ServerID, in.GroupID, in.Comparator, in.Threshold, in.For, in.Interval, in.Severity, in.Enabled}
		if r.PathValue("id") == "" {
			_, err := tx.Exec(ctx, `INSERT INTO alert_rules (name, metric, server_id, group_id, comparator, threshold, for_seconds, interval_seconds, severity, enabled)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, args...)
			return in.Name, nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		return in.Name, nil, affected(tx.Exec(ctx, `UPDATE alert_rules SET name = $1, metric = $2, server_id = $3, group_id = $4, comparator = $5,
			threshold = $6, for_seconds = $7, interval_seconds = $8, severity = $9, enabled = $10 WHERE id = $11`, append(args, id)...))
	})
}

func (a *API) listMaintenance(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT m.*, s.name AS server, g.name AS group_name FROM maintenance_windows m
		LEFT JOIN servers s ON s.id = m.server_id LEFT JOIN server_groups g ON g.id = m.group_id
		WHERE m.ends_at > now() - interval '7 days' ORDER BY m.starts_at DESC`)
}

func (a *API) createMaintenance(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Name     string
		ServerID *int64    `json:"server_id"`
		GroupID  *int64    `json:"group_id"`
		StartsAt time.Time `json:"starts_at"`
		EndsAt   time.Time `json:"ends_at"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name == "" || len(in.Name) > 100 || in.StartsAt.IsZero() {
		fail(w, http.StatusBadRequest, "name and start are required")
		return
	}
	a.change(w, r, u, "maintenance.create", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		_, err := tx.Exec(ctx, `INSERT INTO maintenance_windows (name, server_id, group_id, starts_at, ends_at) VALUES ($1, $2, $3, $4, $5)`,
			in.Name, in.ServerID, in.GroupID, in.StartsAt, in.EndsAt)
		return in.Name, nil, err
	})
}

package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

var serverSorts = map[string]string{"name": "lower(name)", "ip": "ip", "os": "os", "cpu": "cpu", "memory": "memory",
	"disk": "disk", "uptime": "uptime", "heartbeat": "last_heartbeat_at", "status": "status"}

const serverFilter = ` FROM server_overview WHERE
	($1 = '' OR name ILIKE '%' || $1 || '%' OR ip ILIKE '%' || $1 || '%' OR os ILIKE '%' || $1 || '%')
	AND ($2 = '' OR status = $2) AND ($3 = 0 OR group_id = $3) AND ($4 = '' OR $4 = ANY(tags))`

// listServers supports q, status, group, tag, sort, desc, page and size. It replies {total, items}.
func (a *API) listServers(w http.ResponseWriter, r *http.Request, _ user) {
	q := r.URL.Query()
	order, ok := serverSorts[q.Get("sort")]
	if !ok {
		order = "lower(name)"
	}
	if q.Get("desc") == "true" {
		order += " DESC"
	}
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("size"))
	if size < 1 || size > 500 {
		size = 25
	}
	group, _ := strconv.ParseInt(q.Get("group"), 10, 64)
	search := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q.Get("q"))
	args := []any{search, q.Get("status"), group, q.Get("tag")}
	var out string
	err := a.DB.QueryRow(r.Context(), `SELECT json_build_object(
		'total', (SELECT count(*)`+serverFilter+`),
		'items', (SELECT COALESCE(json_agg(t), '[]') FROM (SELECT *`+serverFilter+
		` ORDER BY `+order+` NULLS LAST, id LIMIT $5 OFFSET $6) t))::text`,
		append(args, size, max(0, page)*size)...).Scan(&out)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(out))
}

func (a *API) getServer(w http.ResponseWriter, r *http.Request, _ user) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var out string
	err = a.DB.QueryRow(r.Context(), `SELECT (row_to_json(o)::jsonb || jsonb_build_object(
			'system', s.system_info, 'latest', s.latest, 'health', s.health,
			'processes', COALESCE((SELECT processes FROM process_snapshots WHERE server_id = s.id), '[]')))::text
		FROM server_overview o JOIN servers s USING (id) WHERE s.id = $1`, id).Scan(&out)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(out))
}

// updateServer replaces name, group, tags and the interval override.
func (a *API) updateServer(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Name     string
		GroupID  *int64 `json:"group_id"`
		Tags     []string
		Interval *int `json:"interval_seconds"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 || len(in.Tags) > 20 {
		fail(w, http.StatusBadRequest, "name must be 1 to 100 characters, with at most 20 tags")
		return
	}
	a.change(w, r, u, "server.update", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		if err := affected(tx.Exec(ctx, `UPDATE servers SET name = $2, group_id = $3 WHERE id = $1`, id, in.Name, in.GroupID)); err != nil {
			return "", nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM server_tags WHERE server_id = $1`, id); err != nil {
			return "", nil, err
		}
		for _, tag := range in.Tags {
			if tag = strings.TrimSpace(tag); tag == "" || len(tag) > 40 {
				continue
			}
			var tagID int64
			if err := tx.QueryRow(ctx, `INSERT INTO tags (name) VALUES ($1) ON CONFLICT (name) DO UPDATE SET name = excluded.name RETURNING id`, tag).Scan(&tagID); err != nil {
				return "", nil, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO server_tags VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, tagID); err != nil {
				return "", nil, err
			}
		}
		if in.Interval == nil {
			_, err = tx.Exec(ctx, `DELETE FROM monitoring_configs WHERE server_id = $1`, id)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO monitoring_configs VALUES ($1, $2) ON CONFLICT (server_id) DO UPDATE SET interval_seconds = $2`, id, *in.Interval)
		}
		return in.Name, nil, err
	})
}

// deleteServer removes the server and its history.
func (a *API) deleteServer(w http.ResponseWriter, r *http.Request, u user) {
	a.change(w, r, u, "server.delete", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		var name string
		if err := tx.QueryRow(ctx, `DELETE FROM servers WHERE id = $1 RETURNING name`, id).Scan(&name); err != nil {
			return "", nil, err
		}
		// Partitioned tables have no foreign keys, so their rows are removed here.
		for _, table := range []string{"host_samples", "disk_samples", "net_samples", "metric_rollups_1m", "metric_rollups_1h", "rollup_dirty"} {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE server_id = $1`, id); err != nil {
				return "", nil, err
			}
		}
		return name, nil, nil
	})
}

func (a *API) listGroups(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT g.id, g.name, count(s.id) AS servers FROM server_groups g LEFT JOIN servers s ON s.group_id = g.id GROUP BY g.id ORDER BY g.name`)
}

func (a *API) listTags(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT name FROM tags t WHERE EXISTS (SELECT 1 FROM server_tags WHERE tag_id = t.id) ORDER BY name`)
}

// saveGroup creates a group, or renames it when the path has an id.
func (a *API) saveGroup(w http.ResponseWriter, r *http.Request, u user) {
	var in struct{ Name string }
	if !decode(w, r, &in) {
		return
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" || len(in.Name) > 100 {
		fail(w, http.StatusBadRequest, "name must be 1 to 100 characters")
		return
	}
	a.change(w, r, u, "group.save", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		if r.PathValue("id") == "" {
			_, err := tx.Exec(ctx, `INSERT INTO server_groups (name) VALUES ($1)`, in.Name)
			return in.Name, nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		return in.Name, nil, affected(tx.Exec(ctx, `UPDATE server_groups SET name = $2 WHERE id = $1`, id, in.Name))
	})
}

// deleteByID returns a handler deleting one row of a fixed table.
func (a *API) deleteByID(table, action string) handler {
	return func(w http.ResponseWriter, r *http.Request, u user) {
		a.change(w, r, u, action, func(ctx context.Context, tx pgx.Tx) (string, any, error) {
			id, err := pathID(r)
			if err != nil {
				return "", nil, err
			}
			return table + " " + r.PathValue("id"), nil, affected(tx.Exec(ctx, `DELETE FROM `+table+` WHERE id = $1`, id))
		})
	}
}

func (a *API) overview(w http.ResponseWriter, r *http.Request, _ user) {
	var out string
	err := a.DB.QueryRow(r.Context(), `SELECT json_build_object(
		'total', count(*), 'online', count(*) FILTER (WHERE status IN ('online', 'warning', 'critical')),
		'offline', count(*) FILTER (WHERE status = 'offline'), 'pending', count(*) FILTER (WHERE status = 'pending'),
		'warning', count(*) FILTER (WHERE status = 'warning'), 'critical', count(*) FILTER (WHERE status = 'critical'),
		'cpu', avg(cpu) FILTER (WHERE status <> 'offline'), 'memory', avg(memory) FILTER (WHERE status <> 'offline'),
		'storage_bytes', COALESCE(sum(storage_bytes), 0),
		'rx', COALESCE(sum(rx) FILTER (WHERE status <> 'offline'), 0), 'tx', COALESCE(sum(tx) FILTER (WHERE status <> 'offline'), 0),
		'alerts', (SELECT count(*) FROM alert_events WHERE resolved_at IS NULL AND NOT suppressed))::text
		FROM server_overview`).Scan(&out)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(out))
}

// fleetHealth lists every server's security and database state, and the state of this platform's own database.
func (a *API) fleetHealth(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT
		(SELECT COALESCE(json_agg(t), '[]') FROM (SELECT o.id, o.name, o.status, o.cpu, o.memory, o.disk, s.health
			FROM server_overview o JOIN servers s USING (id) ORDER BY lower(o.name), o.id) t) AS servers,
		pg_database_size(current_database()) AS db_bytes,
		(SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()) AS db_connections,
		current_setting('max_connections')::int AS db_max_connections,
		(SELECT round(100.0 * blks_hit / NULLIF(blks_hit + blks_read, 0), 2) FROM pg_stat_database WHERE datname = current_database()) AS db_cache_hit`)
}

func (a *API) getSettings(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT default_interval, offline_after, raw_hours, rollup_1m_days, rollup_1h_days FROM settings`)
}

func (a *API) saveSettings(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		DefaultInterval int `json:"default_interval"`
		OfflineAfter    int `json:"offline_after"`
		RawHours        int `json:"raw_hours"`
		MinuteDays      int `json:"rollup_1m_days"`
		HourDays        int `json:"rollup_1h_days"`
	}
	if !decode(w, r, &in) {
		return
	}
	a.change(w, r, u, "settings.update", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		_, err := tx.Exec(ctx, `UPDATE settings SET default_interval = $1, offline_after = $2, raw_hours = $3, rollup_1m_days = $4, rollup_1h_days = $5`,
			in.DefaultInterval, in.OfflineAfter, in.RawHours, in.MinuteDays, in.HourDays)
		return "", nil, err
	})
}

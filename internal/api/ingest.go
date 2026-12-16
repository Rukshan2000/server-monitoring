package api

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"monitor/internal/wire"
)

const (
	maxCompressed   = 4 << 20
	maxDecompressed = 32 << 20
	maxAge          = 48 * time.Hour // raw retention: older samples have nowhere to go
	maxSkew         = 5 * time.Minute
	maxIngests      = 16 // concurrent ingest requests; beyond this agents are told to retry
)

func (a *API) enroll(w http.ResponseWriter, r *http.Request) {
	if !a.enrolls.allow(a.clientIP(r), 30, time.Minute) {
		tooBusy(w, http.StatusTooManyRequests, 60)
		return
	}
	var in wire.EnrollRequest
	if !decode(w, r, &in) {
		return
	}
	if len(in.Version) > 64 {
		fail(w, http.StatusBadRequest, "invalid version")
		return
	}
	out := wire.EnrollResponse{Token: rand.Text()}
	err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
		ctx := r.Context()
		// Marking the token used and reading it in one statement makes it single-use under concurrency.
		if err := tx.QueryRow(ctx, `UPDATE enrollment_tokens SET used_at = now()
			WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now() RETURNING server_id`,
			hashToken(in.Token)).Scan(&out.ServerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_tokens SET revoked_at = now() WHERE server_id = $1 AND revoked_at IS NULL`, out.ServerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO server_agents (server_id, agent_uid, version) VALUES ($1, $2, $3)
			ON CONFLICT (server_id) DO UPDATE SET agent_uid = $2, version = $3, registered_at = now()`,
			out.ServerID, in.AgentUID, in.Version); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO agent_tokens (token_hash, server_id) VALUES ($1, $2)`, hashToken(out.Token), out.ServerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE servers SET system_info = $2 WHERE id = $1`, out.ServerID, in.System); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_logs (action, target, ip) VALUES ('agent.enroll', 'server ' || $1::bigint, $2)`,
			out.ServerID, a.clientIP(r))
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, http.StatusUnauthorized, "invalid or expired enrollment token")
	case badData(err):
		fail(w, http.StatusBadRequest, "invalid enrollment data")
	case err != nil:
		internal(w, err)
	default:
		reply(w, http.StatusCreated, out)
	}
}

// badData reports errors caused by the values sent, which retrying cannot fix.
func badData(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "22") || pg.Code == "23505")
}

func tooBusy(w http.ResponseWriter, status, retryAfter int) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	fail(w, status, "try again later")
}

func (a *API) ingest(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	var serverID int64
	err := a.DB.QueryRow(r.Context(), `SELECT server_id FROM agent_tokens WHERE token_hash = $1 AND revoked_at IS NULL`,
		hashToken(token)).Scan(&serverID)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusUnauthorized, "invalid agent token")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	if !a.ingests.allow(strconv.FormatInt(serverID, 10), 300, time.Minute) {
		tooBusy(w, http.StatusTooManyRequests, 30)
		return
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		tooBusy(w, http.StatusServiceUnavailable, 5)
		return
	}

	var body io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		if body, err = gzip.NewReader(r.Body); err != nil {
			fail(w, http.StatusBadRequest, "invalid gzip")
			return
		}
	}
	var batch wire.Batch
	// Unknown fields are ignored so that newer agents keep working against an older server.
	if err := json.NewDecoder(http.MaxBytesReader(w, io.NopCloser(body), maxDecompressed)).Decode(&batch); err != nil {
		fail(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := a.store(r.Context(), serverID, &batch)
	switch {
	case errors.Is(err, errTooLarge):
		fail(w, http.StatusBadRequest, err.Error())
	case badData(err):
		fail(w, http.StatusBadRequest, "invalid sample values")
	case err != nil:
		internal(w, err)
	default:
		a.hub.publish("server", serverID)
		reply(w, http.StatusOK, res)
	}
}

var errTooLarge = errors.New("batch exceeds limits")

// accept validates sizes and drops samples outside the time range the server stores.
func accept(batch *wire.Batch, now time.Time) ([]wire.Sample, error) {
	if len(batch.Samples) > wire.MaxBatch || len(batch.Version) > 64 || len(batch.Services) > maxServicesPerServer {
		return nil, errTooLarge
	}
	if h := batch.Health; h != nil && (len(h.PublicPorts) > wire.MaxPorts || len(h.Databases) > wire.MaxDatabases ||
		len(h.Firewall)+len(h.SSHRootLogin)+len(h.SSHPasswordAuth) > 96) {
		return nil, errTooLarge
	}
	if len(batch.Logins) > wire.MaxLogins {
		return nil, errTooLarge
	}
	for _, l := range batch.Logins {
		if len(l.User)+len(l.IP)+len(l.Method)+len(l.Key) > 300 {
			return nil, errTooLarge
		}
	}
	kept := make([]wire.Sample, 0, len(batch.Samples))
	for _, s := range batch.Samples {
		if len(s.Disks) > wire.MaxDevices || len(s.Net) > wire.MaxDevices || len(s.Processes) > wire.MaxProcesses || len(s.TCPStates) > 32 {
			return nil, errTooLarge
		}
		if s.TS.Before(now.Add(-maxAge)) || s.TS.After(now.Add(maxSkew)) {
			continue
		}
		s.TS = s.TS.UTC().Truncate(time.Microsecond)
		// SQL expands these arrays, which must not be JSON null.
		if s.Disks == nil {
			s.Disks = []wire.Disk{}
		}
		if s.Net == nil {
			s.Net = []wire.Iface{}
		}
		kept = append(kept, s)
	}
	return kept, nil
}

// Each statement takes (server id, samples as JSON). Conflicts are ignored so agent retries are harmless.
const insertHost = `INSERT INTO host_samples (server_id, ts, cpu_usage, cpu_user, cpu_system, cpu_idle, cpu_iowait, cpu_mhz,
	load1, load5, load15, mem_total, mem_used, mem_available, mem_free, mem_cached, mem_buffers, swap_total, swap_used,
	uptime_seconds, process_count, tcp_states)
SELECT $1, (s->>'ts')::timestamptz, (c->>'usage')::real, (c->>'user')::real, (c->>'system')::real, (c->>'idle')::real,
	(c->>'iowait')::real, (c->>'mhz')::real, (c->>'load1')::real, (c->>'load5')::real, (c->>'load15')::real,
	(m->>'total')::bigint, (m->>'used')::bigint, (m->>'available')::bigint, (m->>'free')::bigint, (m->>'cached')::bigint,
	(m->>'buffers')::bigint, (m->>'swap_total')::bigint, (m->>'swap_used')::bigint,
	(s->>'uptime_seconds')::bigint, (s->>'process_count')::int, s->'tcp_states'
FROM jsonb_array_elements($2::jsonb) s, LATERAL (SELECT s->'cpu' AS c, s->'memory' AS m) x
ON CONFLICT DO NOTHING`

// The JSON field names of wire.Disk and wire.Iface are the column names.
const insertDisks = `INSERT INTO disk_samples
SELECT (jsonb_populate_record(NULL::disk_samples, d || jsonb_build_object('server_id', $1::bigint, 'ts', s->'ts'))).*
FROM jsonb_array_elements($2::jsonb) s, jsonb_array_elements(s->'disks') d
ON CONFLICT DO NOTHING`

const insertNet = `INSERT INTO net_samples
SELECT (jsonb_populate_record(NULL::net_samples, n || jsonb_build_object('server_id', $1::bigint, 'ts', s->'ts'))).*
FROM jsonb_array_elements($2::jsonb) s, jsonb_array_elements(s->'net') n
ON CONFLICT DO NOTHING`

func (a *API) store(ctx context.Context, serverID int64, batch *wire.Batch) (wire.IngestResponse, error) {
	samples, err := accept(batch, time.Now())
	res := wire.IngestResponse{Accepted: len(samples), Skipped: len(batch.Samples) - len(samples)}
	if err != nil {
		return res, err
	}
	for _, s := range samples {
		if err := a.ensurePartitions(ctx, s.TS, rawTables[:3]); err != nil {
			return res, err
		}
	}
	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if len(samples) > 0 {
			raw, err := json.Marshal(samples)
			if err != nil {
				return err
			}
			for _, q := range []string{insertHost, insertDisks, insertNet} {
				if _, err := tx.Exec(ctx, q, serverID, string(raw)); err != nil {
					return err
				}
			}
			oldest, latest := samples[0], samples[0]
			for _, s := range samples {
				if s.TS.After(latest.TS) {
					latest = s
				}
				if s.TS.Before(oldest.TS) {
					oldest = s
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO rollup_dirty VALUES ($1, $2)
				ON CONFLICT (server_id) DO UPDATE SET since = LEAST(rollup_dirty.since, excluded.since)`, serverID, oldest.TS); err != nil {
				return err
			}
			current := latest
			current.Processes = nil // kept in process_snapshots
			if _, err := tx.Exec(ctx, `UPDATE servers SET latest = $2 WHERE id = $1
				AND (latest IS NULL OR (latest->>'ts')::timestamptz < $3)`, serverID, current, latest.TS); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO process_snapshots VALUES ($1, $2, $3)
				ON CONFLICT (server_id) DO UPDATE SET ts = $2, processes = $3 WHERE process_snapshots.ts < $2`,
				serverID, latest.TS, latest.Processes); err != nil {
				return err
			}
		}
		if batch.System != nil {
			if _, err := tx.Exec(ctx, `UPDATE servers SET system_info = $2 WHERE id = $1`, serverID, batch.System); err != nil {
				return err
			}
		}
		if batch.Health != nil {
			if _, err := tx.Exec(ctx, `UPDATE servers SET health = $2::jsonb || jsonb_build_object('checked_at', now()) WHERE id = $1`,
				serverID, batch.Health); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE server_agents SET version = $2 WHERE server_id = $1 AND version <> $2`, serverID, batch.Version); err != nil {
			return err
		}
		for _, l := range batch.Logins {
			if err := recordLogin(ctx, tx, serverID, l); err != nil {
				return err
			}
		}
		for _, s := range batch.Services {
			if _, err := tx.Exec(ctx, `INSERT INTO service_status
				SELECT id, now(), $3, $4, $5, $6 FROM service_monitors WHERE server_id = $1 AND unit = $2
				ON CONFLICT (monitor_id) DO UPDATE SET ts = now(), active_state = $3, sub_state = $4, restart_count = $5, state_changed_at = $6`,
				serverID, s.Unit, s.ActiveState, s.SubState, s.RestartCount, s.ChangedAt); err != nil {
				return err
			}
		}
		// Reply with what the agent should do from now on.
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT interval_seconds FROM monitoring_configs WHERE server_id = $1), default_interval),
			ARRAY(SELECT unit FROM service_monitors WHERE server_id = $1 ORDER BY unit) FROM settings`,
			serverID).Scan(&res.Interval, &res.Services); err != nil {
			return err
		}
		// Server time, so agent clock skew cannot fake or hide a heartbeat.
		_, err := tx.Exec(ctx, `UPDATE servers SET last_heartbeat_at = now() WHERE id = $1`, serverID)
		return err
	})
	return res, err
}

// recordLogin stores an SSH login as an already closed event, so that it appears in the alert
// history without changing the server's status, and tells every enabled channel about it.
func recordLogin(ctx context.Context, tx pgx.Tx, serverID int64, l wire.Login) error {
	if age := time.Since(l.At); age > 24*time.Hour || age < -maxSkew {
		return nil
	}
	summary := "SSH login: " + l.User + " from " + l.IP + " (" + l.Method + ") at " + l.At.UTC().Format("2006-01-02 15:04:05 UTC")
	if l.Key != "" {
		summary += ", key " + l.Key
	}
	// The exact time identifies the login, so a retried batch is not reported twice.
	series := l.At.UTC().Format(time.RFC3339Nano)
	_, err := tx.Exec(ctx, `WITH added AS (
		INSERT INTO alert_events (server_id, series, severity, summary, resolved_at)
		SELECT $1, $2, 'info', $3, now()
		WHERE NOT EXISTS (SELECT 1 FROM alert_events WHERE server_id = $1 AND series = $2 AND rule_id IS NULL)
		RETURNING id)
		INSERT INTO alert_notifications (event_id, channel_id, kind)
		SELECT added.id, c.id, 'firing' FROM added, notification_channels c WHERE c.enabled`, serverID, series, summary)
	return err
}

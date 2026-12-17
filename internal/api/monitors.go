package api

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	maxServicesPerServer = 50
	maxConcurrentChecks  = 20
)

// UnitName matches the systemd unit names accepted for monitoring; none can be read as an option.
var unitName = regexp.MustCompile(`^[A-Za-z0-9_@.:][A-Za-z0-9_@.:-]{0,254}$`)

func (a *API) listServices(w http.ResponseWriter, r *http.Request, _ user) {
	server, _ := strconv.ParseInt(r.URL.Query().Get("server"), 10, 64)
	a.queryJSON(w, r, `SELECT m.id, m.server_id, s.name AS server, m.unit, t.active_state, t.sub_state, t.restart_count, t.state_changed_at, t.ts
		FROM service_monitors m JOIN servers s ON s.id = m.server_id LEFT JOIN service_status t ON t.monitor_id = m.id
		WHERE $1 = 0 OR m.server_id = $1 ORDER BY s.name, m.unit`, server)
}

func (a *API) createService(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		ServerID int64 `json:"server_id"`
		Unit     string
	}
	if !decode(w, r, &in) {
		return
	}
	if !strings.Contains(in.Unit, ".") {
		in.Unit += ".service"
	}
	if !unitName.MatchString(in.Unit) {
		fail(w, http.StatusBadRequest, "invalid unit name")
		return
	}
	a.change(w, r, u, "service.create", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM service_monitors WHERE server_id = $1`, in.ServerID).Scan(&n); err != nil {
			return "", nil, err
		}
		if n >= maxServicesPerServer {
			return "", nil, errTooMany
		}
		_, err := tx.Exec(ctx, `INSERT INTO service_monitors (server_id, unit) VALUES ($1, $2)`, in.ServerID, in.Unit)
		return in.Unit, nil, err
	})
}

var errTooMany = errors.New("too many services on this server")

// Endpoint monitors -----------------------------------------------------------

func (a *API) listEndpoints(w http.ResponseWriter, r *http.Request, _ user) {
	server, _ := strconv.ParseInt(r.URL.Query().Get("server"), 10, 64)
	a.queryJSON(w, r, `SELECT m.*, s.name AS server, r.ts, r.up, r.response_ms, r.status_code, r.cert_expires_at, r.error,
		(SELECT json_agg(json_build_object('up', h.up, 'ms', h.response_ms) ORDER BY h.ts) FROM
			(SELECT ts, up, response_ms FROM endpoint_results WHERE monitor_id = m.id ORDER BY ts DESC LIMIT 40) h) AS recent,
		(SELECT 100.0 * avg(up::int) FROM endpoint_results WHERE monitor_id = m.id AND ts > now() - interval '24 hours') AS uptime
		FROM endpoint_monitors m LEFT JOIN servers s ON s.id = m.server_id
		LEFT JOIN LATERAL (SELECT * FROM endpoint_results WHERE monitor_id = m.id AND ts > now() - interval '2 days' ORDER BY ts DESC LIMIT 1) r ON true
		WHERE $1 = 0 OR m.server_id = $1 ORDER BY m.name`, server)
}

func validTarget(kind, target string) bool {
	switch kind {
	case "http":
		u, err := url.Parse(target)
		return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
	case "tcp":
		host, port, err := net.SplitHostPort(target)
		n, err2 := strconv.Atoi(port)
		return err == nil && err2 == nil && host != "" && n > 0 && n < 65536
	}
	return false
}

// setKnownDown mutes or unmutes an endpoint. Muting closes its open alerts at once,
// so that the server it belongs to no longer shows them.
func (a *API) setKnownDown(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		KnownDown bool `json:"known_down"`
	}
	if !decode(w, r, &in) {
		return
	}
	action := "endpoint.monitor"
	if in.KnownDown {
		action = "endpoint.known_down"
	}
	a.change(w, r, u, action, func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		var name string
		var server *int64
		if err := tx.QueryRow(ctx, `UPDATE endpoint_monitors SET known_down = $2 WHERE id = $1 RETURNING name, server_id`,
			id, in.KnownDown).Scan(&name, &server); err != nil {
			return "", nil, err
		}
		if in.KnownDown {
			_, err = tx.Exec(ctx, `UPDATE alert_events e SET resolved_at = now() FROM alert_rules r
				WHERE r.id = e.rule_id AND r.metric LIKE 'endpoint.%' AND e.resolved_at IS NULL
				AND e.series = $1 AND e.server_id IS NOT DISTINCT FROM $2`, name, server)
		}
		return name, nil, err
	})
}

func (a *API) saveEndpoint(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		ServerID *int64 `json:"server_id"`
		Name     string
		Kind     string
		Target   string
		Interval int `json:"interval_seconds"`
		Timeout  int `json:"timeout_ms"`
		Enabled  bool
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name == "" || len(in.Name) > 100 || len(in.Target) > 2000 || !validTarget(in.Kind, in.Target) {
		fail(w, http.StatusBadRequest, "a name and a valid target are required (http(s) URL without credentials, or host:port)")
		return
	}
	a.change(w, r, u, "endpoint.save", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		args := []any{in.ServerID, in.Name, in.Kind, in.Target, in.Interval, in.Timeout, in.Enabled}
		if r.PathValue("id") == "" {
			_, err := tx.Exec(ctx, `INSERT INTO endpoint_monitors (server_id, name, kind, target, interval_seconds, timeout_ms, enabled)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, args...)
			return in.Name + " " + in.Target, nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		// Open alerts are matched to their endpoint by server and name, so they follow it when either changes.
		if _, err := tx.Exec(ctx, `UPDATE alert_events e SET server_id = $1, series = $2 FROM endpoint_monitors m, alert_rules r
			WHERE m.id = $3 AND r.id = e.rule_id AND r.metric LIKE 'endpoint.%' AND e.series = m.name AND e.resolved_at IS NULL`,
			in.ServerID, in.Name, id); err != nil {
			return "", nil, err
		}
		return in.Name + " " + in.Target, nil, affected(tx.Exec(ctx, `UPDATE endpoint_monitors SET server_id = $1, name = $2, kind = $3,
			target = $4, interval_seconds = $5, timeout_ms = $6, enabled = $7 WHERE id = $8`, append(args, id)...))
	})
}

type endpoint struct {
	ID        int64
	Kind      string
	Target    string
	TimeoutMS int
	Interval  int
}

type checkResult struct {
	up     bool
	ms     float64
	status *int
	cert   *time.Time
	err    string
}

// dialer refuses addresses that checks have no business reaching. Control sees the resolved
// address of every connection, so DNS tricks and redirects are covered too.
func (a *API) dialer() *net.Dialer {
	return &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		ip := net.ParseIP(host)
		if err != nil || ip == nil || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
			ip.Equal(net.ParseIP("fd00:ec2::254")) || (ip.IsLoopback() && !a.AllowLoopbackChecks) {
			return fmt.Errorf("address %s is blocked", host)
		}
		return nil
	}}
}

func (a *API) check(ctx context.Context, e endpoint) checkResult {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(e.TimeoutMS)*time.Millisecond)
	defer cancel()
	start := time.Now()
	var res checkResult
	err := func() error {
		if e.Kind == "tcp" {
			conn, err := a.dialer().DialContext(ctx, "tcp", e.Target)
			if err == nil {
				conn.Close()
				res.up = true
			}
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.Target, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "server-monitor")
		// No proxy and no connection reuse: each check measures a fresh connection.
		client := &http.Client{Transport: &http.Transport{DialContext: a.dialer().DialContext, DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{RootCAs: a.CheckRoots}}}
		out, err := client.Do(req)
		if err != nil {
			return err
		}
		defer out.Body.Close()
		io.Copy(io.Discard, io.LimitReader(out.Body, 64<<10))
		res.status = &out.StatusCode
		res.up = out.StatusCode < 400
		if out.TLS != nil && len(out.TLS.PeerCertificates) > 0 {
			res.cert = &out.TLS.PeerCertificates[0].NotAfter
		}
		return nil
	}()
	res.ms = float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		res.err = err.Error()
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) && len(certErr.UnverifiedCertificates) > 0 {
			res.cert = &certErr.UnverifiedCertificates[0].NotAfter // report expiry even when it is why the check failed
		}
	}
	return res
}

// RunChecks starts every due endpoint check and returns once they finish.
func (a *API) RunChecks(ctx context.Context) error {
	rows, _ := a.DB.Query(ctx, `SELECT m.id, m.kind, m.target, m.timeout_ms, m.interval_seconds FROM endpoint_monitors m
		WHERE m.enabled AND NOT EXISTS (SELECT 1 FROM endpoint_results r WHERE r.monitor_id = m.id
			AND r.ts > now() - make_interval(secs => m.interval_seconds)) LIMIT 500`)
	due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[endpoint])
	if err != nil || len(due) == 0 {
		return err
	}
	if err := a.ensurePartitions(ctx, time.Now(), rawTables[3:]); err != nil {
		return err
	}
	slots := make(chan struct{}, maxConcurrentChecks)
	errs := make(chan error, len(due))
	for _, e := range due {
		slots <- struct{}{}
		go func() {
			defer func() { <-slots }()
			res := a.check(ctx, e)
			_, err := a.DB.Exec(ctx, `INSERT INTO endpoint_results VALUES ($1, now(), $2, $3, $4, $5, NULLIF($6, '')) ON CONFLICT DO NOTHING`,
				e.ID, res.up, res.ms, res.status, res.cert, strings.ToValidUTF8(res.err, "?"))
			errs <- err
		}()
	}
	for range due {
		err = errors.Join(err, <-errs)
	}
	a.hub.publish("endpoint", 0)
	return err
}

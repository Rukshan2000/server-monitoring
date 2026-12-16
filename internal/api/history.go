package api

import (
	"net/http"
	"strings"
	"time"
)

type window struct {
	span   time.Duration
	table  string // "" reads raw samples
	bucket time.Duration
}

// Each range yields at most about 700 points per series.
var windows = map[string]window{
	"5m":  {5 * time.Minute, "", 5 * time.Second},
	"15m": {15 * time.Minute, "", 10 * time.Second},
	"1h":  {time.Hour, "", 10 * time.Second},
	"6h":  {6 * time.Hour, "metric_rollups_1m", time.Minute},
	"24h": {24 * time.Hour, "metric_rollups_1m", 3 * time.Minute},
	"7d":  {7 * 24 * time.Hour, "metric_rollups_1m", 20 * time.Minute},
	"30d": {30 * 24 * time.Hour, "metric_rollups_1h", time.Hour},
}

func parseWindow(w http.ResponseWriter, r *http.Request) (window, bool) {
	v, ok := windows[r.URL.Query().Get("range")]
	if !ok {
		fail(w, http.StatusBadRequest, "range must be one of 5m, 15m, 1h, 6h, 24h, 7d, 30d")
	}
	return v, ok
}

// serverHistory returns [{metric, series, points: [[unix, avg, max]]}].
func (a *API) serverHistory(w http.ResponseWriter, r *http.Request, _ user) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	metrics := strings.Split(r.URL.Query().Get("metric"), ",")
	source := `SELECT metric, series, ts, value AS avg, value AS max FROM metric_points`
	if win.table != "" {
		source = `SELECT metric, series, ts, avg, max FROM ` + win.table
	}
	a.queryJSON(w, r, `SELECT metric, series, json_agg(json_build_array(t, v, m) ORDER BY t) AS points FROM (
			SELECT metric, series, extract(epoch FROM date_bin($4, ts, 'epoch'))::bigint AS t, avg(avg)::real AS v, max(max)::real AS m
			FROM (`+strings.Replace(source, " FROM ", ", server_id FROM ", 1)+`) s
			WHERE server_id = $1 AND metric = ANY($2) AND ts >= $3
			GROUP BY 1, 2, 3) p
		GROUP BY metric, series ORDER BY metric, series`, id, metrics, time.Now().Add(-win.span), win.bucket)
}

// fleetHistory sums traffic and averages CPU and memory over all servers.
// With by=server it returns one series per server instead, named after it.
func (a *API) fleetHistory(w http.ResponseWriter, r *http.Request, _ user) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	source := `SELECT metric, server_id, series, ts, value AS v FROM metric_points`
	if win.table != "" {
		source = `SELECT metric, server_id, series, ts, avg AS v FROM ` + win.table
	}
	// Disks and interfaces are combined per server first: busiest disk, summed traffic.
	perServer := `SELECT metric, server_id, t, (CASE WHEN metric LIKE 'net.%' THEN sum(v) ELSE max(v) END) AS v FROM (
			SELECT metric, server_id, series, extract(epoch FROM date_bin($2, ts, 'epoch'))::bigint AS t, avg(v) AS v
			FROM (` + source + `) raw WHERE metric IN ('cpu.usage', 'memory.usage', 'net.rx', 'net.tx') AND ts >= $1
			GROUP BY 1, 2, 3, 4) per_series
		GROUP BY 1, 2, 3`
	points := `SELECT metric, '' AS series, t, (CASE WHEN metric LIKE 'net.%' THEN sum(v) ELSE avg(v) END)::real AS v
		FROM (` + perServer + `) p GROUP BY 1, 3`
	if r.URL.Query().Get("by") == "server" {
		points = `SELECT metric, s.name AS series, t, v::real AS v FROM (` + perServer + `) p JOIN servers s ON s.id = p.server_id`
	}
	a.queryJSON(w, r, `SELECT metric, series, json_agg(json_build_array(t, v, v) ORDER BY t) AS points FROM (`+points+`) q
		GROUP BY metric, series ORDER BY metric, series`, time.Now().Add(-win.span), win.bucket)
}

func (a *API) endpointHistory(w http.ResponseWriter, r *http.Request, _ user) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	since := time.Now().Add(-win.span)
	source := `SELECT ts, response_ms AS avg, response_ms AS max FROM endpoint_results WHERE monitor_id = $1 AND ts >= $2`
	// Raw results cover at least 48 hours; longer ranges use the hourly rollup.
	if win.span > 48*time.Hour {
		source = `SELECT ts, avg_response_ms AS avg, max_response_ms AS max FROM endpoint_rollups_1h WHERE monitor_id = $1 AND ts >= $2`
	}
	a.queryJSON(w, r, `SELECT 'endpoint.response_time' AS metric, '' AS series, json_agg(json_build_array(t, v, m) ORDER BY t) AS points FROM (
			SELECT extract(epoch FROM date_bin($3, ts, 'epoch'))::bigint AS t, avg(avg)::real AS v, max(max)::real AS m
			FROM (`+source+`) s GROUP BY 1) p HAVING count(*) > 0`, id, since, win.bucket)
}

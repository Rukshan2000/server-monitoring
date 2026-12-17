package api

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"monitor/internal/wire"
)

var bg = context.Background()

type env struct {
	*API
	h                       http.Handler
	admin, operator, viewer *http.Cookie
}

func newEnv(t *testing.T) env {
	a, h := setup(t)
	a.SecretKey = []byte(rand.Text() + "123456")
	return env{a, h, login(t, h, "admin@example.com", password), login(t, h, "operator@example.com", password), login(t, h, "viewer@example.com", password)}
}

func (e env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.DB.Exec(bg, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func scalar[T any](t *testing.T, e env, sql string, args ...any) (v T) {
	t.Helper()
	if err := e.DB.QueryRow(bg, sql, args...).Scan(&v); err != nil {
		t.Fatal(sql, err)
	}
	return v
}

func (e env) get(t *testing.T, path string, out any) {
	t.Helper()
	w := call(e.h, "GET", path, "", e.viewer)
	want(t, w, 200)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(path, err, w.Body)
		}
	}
}

// server creates a server and returns its id and a function that ingests samples for it.
func (e env) server(t *testing.T, name string) (int64, func(...wire.Sample) wire.IngestResponse) {
	t.Helper()
	id := createServer(t, e.h, e.admin, name).ID
	e.exec(t, `INSERT INTO agent_tokens (token_hash, server_id) VALUES ($1, $2)`, hashToken(name), id)
	return id, func(samples ...wire.Sample) wire.IngestResponse {
		t.Helper()
		body, _ := json.Marshal(wire.Batch{Version: "1.0.0", Samples: samples})
		w := call(e.h, "POST", "/api/agent/metrics", string(body), nil, "Authorization", "Bearer "+name)
		want(t, w, 200)
		var res wire.IngestResponse
		json.Unmarshal(w.Body.Bytes(), &res)
		return res
	}
}

func cpu(ts time.Time, usage float64) wire.Sample {
	s := sample(ts)
	s.CPU.Usage = usage
	s.Disks = []wire.Disk{{Mount: "/", Total: 100, Used: 90, Free: 10, InodesTotal: 10, InodesUsed: 1}}
	return s
}

type series struct {
	Metric, Series string
	Points         [][3]float64
}

func TestRollupHistoryAndLateData(t *testing.T) {
	e := newEnv(t)
	id, ingest := e.server(t, "s1")
	minute := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	ingest(cpu(minute, 10), cpu(minute.Add(10*time.Second), 30))
	if err := e.Rollup(bg); err != nil {
		t.Fatal(err)
	}
	row := `SELECT avg::text || ' ' || min || ' ' || max || ' ' || samples FROM metric_rollups_1m WHERE server_id = $1 AND metric = 'cpu.usage' AND ts = $2`
	if got := scalar[string](t, e, row, id, minute); got != "20 10 30 2" {
		t.Fatal(got)
	}
	// A queued sample arriving late is folded into its minute and hour.
	ingest(cpu(minute.Add(20*time.Second), 80))
	if err := e.Rollup(bg); err != nil {
		t.Fatal(err)
	}
	if got := scalar[string](t, e, row, id, minute); got != "40 10 80 3" {
		t.Fatal(got)
	}
	if n := scalar[int](t, e, `SELECT sum(samples)::int FROM metric_rollups_1h WHERE server_id = $1 AND metric = 'cpu.usage'`, id); n != 3 {
		t.Fatal("hourly samples", n)
	}
	if n := scalar[int](t, e, `SELECT count(*)::int FROM rollup_dirty`); n != 0 {
		t.Fatal("still dirty")
	}
	var byServer []series
	e.get(t, "/api/overview/history?range=1h&by=server", &byServer)
	if len(byServer) == 0 || byServer[0].Series != "s1" {
		t.Fatalf("per-server history: %+v", byServer)
	}
	for r := range windows {
		var out []series
		if r == "5m" {
			continue // the samples here are 10 minutes old
		}
		e.get(t, "/api/servers/"+strconv.FormatInt(id, 10)+"/history?metric=cpu.usage,disk.usage&range="+r, &out)
		if len(out) != 2 || out[0].Metric != "cpu.usage" || out[1].Series != "/" || len(out[0].Points) == 0 || out[1].Points[0][1] != 90 {
			t.Fatalf("range %s: %+v", r, out)
		}
		e.get(t, "/api/overview/history?range="+r, &out)
		if len(out) == 0 {
			t.Fatal("no fleet history for", r)
		}
	}
	want(t, call(e.h, "GET", "/api/servers/1/history?metric=cpu.usage&range=1y", "", e.viewer), 400)
}

func TestRetention(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	for _, age := range []time.Duration{0, 100 * 24 * time.Hour, 500 * 24 * time.Hour} {
		if err := e.ensurePartitions(bg, now.Add(-age), append(append(rawTables, minuteTables...), monthlyTables...)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Retain(bg, now); err != nil {
		t.Fatal(err)
	}
	children := func(table string) int {
		return scalar[int](t, e, `SELECT count(*)::int FROM pg_inherits WHERE inhparent = $1::regclass`, table)
	}
	for table, n := range map[string]int{"host_samples": 1, "metric_rollups_1m": 1, "metric_rollups_1h": 2, "endpoint_results": 1} {
		if got := children(table); got != n {
			t.Errorf("%s keeps %d partitions, want %d", table, got, n)
		}
	}
}

func TestInventory(t *testing.T) {
	e := newEnv(t)
	id, ingest := e.server(t, "web-1")
	id2, ingest2 := e.server(t, "db-1")
	e.server(t, "idle")
	ingest(cpu(time.Now(), 75))
	ingest2(cpu(time.Now(), 25))
	want(t, call(e.h, "POST", "/api/groups", `{"name":"prod"}`, e.viewer), 403)
	want(t, call(e.h, "POST", "/api/groups", `{"name":"prod"}`, e.operator), 204)
	want(t, call(e.h, "POST", "/api/groups", `{"name":"prod"}`, e.operator), 409)
	path := "/api/servers/" + strconv.FormatInt(id, 10)
	want(t, call(e.h, "PUT", path, `{"name":"web-1","group_id":1,"tags":["edge","eu"],"interval_seconds":30}`, e.operator), 204)
	want(t, call(e.h, "PUT", path, `{"name":"web-1","interval_seconds":1}`, e.operator), 400)
	want(t, call(e.h, "PUT", path, `{"name":"db-1"}`, e.operator), 409)

	var list struct {
		Total int
		Items []struct {
			Name, Status string
			CPU          *float64
			Interval     *int `json:"interval_seconds"`
		}
	}
	for query, names := range map[string]string{"": "db-1,idle,web-1", "sort=cpu&desc=true": "web-1,db-1,idle", "q=WEB": "web-1", "q=%25": "",
		"tag=edge": "web-1", "group=1": "web-1", "status=pending": "idle", "size=1&page=1": "idle", "sort=;drop": "db-1,idle,web-1"} {
		e.get(t, "/api/servers?"+query, &list)
		var got []string
		for _, s := range list.Items {
			got = append(got, s.Name)
		}
		if strings.Join(got, ",") != names {
			t.Errorf("%q returned %v, want %s", query, got, names)
		}
	}
	e.get(t, "/api/servers?q=web", &list)
	if list.Items[0].Interval == nil || *list.Items[0].Interval != 30 {
		t.Fatal("interval override missing from list")
	}
	if res := ingest(cpu(time.Now(), 75)); res.Interval != 30 {
		t.Fatal("agent not told the interval", res.Interval)
	}

	var overview map[string]any
	e.get(t, "/api/overview", &overview)
	if overview["total"] != 3.0 || overview["online"] != 2.0 || overview["pending"] != 1.0 || overview["cpu"] != 50.0 {
		t.Fatal(overview)
	}
	e.exec(t, `UPDATE servers SET last_heartbeat_at = now() - interval '1 hour' WHERE id = $1`, id2)
	e.get(t, "/api/overview", &overview)
	if overview["offline"] != 1.0 {
		t.Fatal(overview)
	}
	var detail struct {
		Latest    wire.Sample
		Processes []wire.Process
		Tags      []string
	}
	e.get(t, path, &detail)
	if detail.Latest.CPU.Usage != 75 || len(detail.Processes) != 1 || len(detail.Tags) != 2 {
		t.Fatalf("%+v", detail)
	}
	want(t, call(e.h, "GET", "/api/servers/999", "", e.viewer), 404)

	want(t, call(e.h, "DELETE", path, "", e.viewer), 403)
	want(t, call(e.h, "DELETE", path, "", e.operator), 204)
	if n := scalar[int](t, e, `SELECT count(*)::int FROM host_samples WHERE server_id = $1`, id); n != 0 {
		t.Fatal("history not deleted")
	}
}

// Every route that changes something must refuse the signed-out and the under-privileged.
func TestAuthorization(t *testing.T) {
	e := newEnv(t)
	for _, route := range []string{"GET /api/overview", "GET /api/events", "GET /api/servers", "GET /api/alerts", "GET /api/rules", "GET /api/services",
		"GET /api/endpoints", "GET /api/settings", "GET /api/channels", "GET /api/audit", "GET /api/users", "GET /api/assignees"} {
		method, path, _ := strings.Cut(route, " ")
		want(t, call(e.h, method, path, "", nil), 401)
	}
	for _, route := range []string{"POST /api/servers", "PUT /api/servers/1", "DELETE /api/servers/1", "POST /api/servers/1/enrollment",
		"POST /api/servers/1/revoke", "POST /api/groups", "DELETE /api/groups/1", "POST /api/alerts/1/acknowledge", "POST /api/alerts/1/assign",
		"POST /api/rules", "PUT /api/rules/1", "DELETE /api/rules/1", "POST /api/maintenance", "DELETE /api/maintenance/1", "POST /api/services",
		"DELETE /api/services/1", "POST /api/endpoints", "PUT /api/endpoints/1", "DELETE /api/endpoints/1", "PUT /api/settings",
		"POST /api/channels", "DELETE /api/channels/1", "POST /api/channels/1/test", "POST /api/users"} {
		method, path, _ := strings.Cut(route, " ")
		want(t, call(e.h, method, path, `{}`, e.viewer), 403)
	}
	for _, route := range []string{"PUT /api/settings", "GET /api/channels", "POST /api/channels", "POST /api/channels/1/test"} {
		method, path, _ := strings.Cut(route, " ")
		want(t, call(e.h, method, path, `{}`, e.operator), 403)
	}
	body := `{"default_interval":15,"offline_after":120,"raw_hours":48,"rollup_1m_days":14,"rollup_1h_days":395}`
	want(t, call(e.h, "PUT", "/api/settings", body, e.admin), 204)
	want(t, call(e.h, "PUT", "/api/settings", strings.Replace(body, `"raw_hours":48`, `"raw_hours":1`, 1), e.admin), 400)
}

// hooks records webhook deliveries.
type hooks struct {
	mu     sync.Mutex
	bodies []string
	status int
}

func (h *hooks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bodies = append(h.bodies, r.URL.Path+" "+string(b))
	if h.status != 0 {
		w.WriteHeader(h.status)
	}
}

func (e env) evaluate(t *testing.T, at time.Time) {
	t.Helper()
	if err := e.Evaluate(bg, at); err != nil {
		t.Fatal(err)
	}
}

func TestAlertLifecycleAndNotifications(t *testing.T) {
	e := newEnv(t)
	sink := &hooks{status: 500}
	srv := httptest.NewServer(sink)
	defer srv.Close()
	e.TelegramURL = srv.URL
	id, ingest := e.server(t, "s1")
	e.exec(t, `DELETE FROM alert_rules`)

	channel := `{"name":"tg","kind":"telegram","enabled":true,"min_severity":"warning","config":{"bot_token":"123:SECRET","chat_id":"42"}}`
	want(t, call(e.h, "POST", "/api/channels", channel, e.admin), 204)
	want(t, call(e.h, "POST", "/api/channels", `{"name":"bad","kind":"slack","min_severity":"warning","config":{"webhook_url":"http://169.254.169.254/"}}`, e.admin), 400)
	if w := call(e.h, "GET", "/api/channels", "", e.admin); strings.Contains(w.Body.String(), "SECRET") {
		t.Fatal("secret returned")
	}
	if strings.Contains(string(scalar[[]byte](t, e, `SELECT config_encrypted FROM notification_channels`)), "SECRET") {
		t.Fatal("secret stored in the clear")
	}

	want(t, call(e.h, "POST", "/api/rules", `{"name":"cpu","metric":"cpu.usage","comparator":">","threshold":80,"for_seconds":300,"interval_seconds":10,"severity":"warning","enabled":true}`, e.operator), 204)
	open := func() int {
		return scalar[int](t, e, `SELECT count(*)::int FROM alert_events WHERE resolved_at IS NULL`)
	}
	start := time.Now()
	ingest(cpu(start.Add(-time.Second), 95))
	e.evaluate(t, start)
	e.evaluate(t, start.Add(4*time.Minute))
	if open() != 0 {
		t.Fatal("fired before for_seconds")
	}
	ingest(cpu(start, 95))
	e.evaluate(t, start.Add(5*time.Minute))
	e.evaluate(t, start.Add(6*time.Minute))
	if open() != 1 || scalar[int](t, e, `SELECT count(*)::int FROM alert_events`) != 1 {
		t.Fatal("want exactly one open alert")
	}
	var list []map[string]any
	e.get(t, "/api/alerts?state=open", &list)
	alert := "/api/alerts/" + strconv.Itoa(int(list[0]["id"].(float64)))
	want(t, call(e.h, "POST", alert+"/acknowledge", "", e.operator), 204)
	want(t, call(e.h, "POST", alert+"/assign", `{"user_id":2}`, e.operator), 204)
	var servers struct{ Items []struct{ Status string } }
	e.get(t, "/api/servers", &servers)
	if servers.Items[0].Status != "warning" {
		t.Fatal(servers.Items)
	}

	// A failed delivery is recorded and retried later, without leaking the token.
	if err := e.Notify(bg); err != nil {
		t.Fatal(err)
	}
	if got := scalar[string](t, e, `SELECT last_error FROM alert_notifications`); got != "service returned 500" {
		t.Fatal(got)
	}
	e.Notify(bg)
	if len(sink.bodies) != 1 {
		t.Fatal("retried immediately")
	}
	sink.status = 0
	e.exec(t, `UPDATE alert_notifications SET next_attempt_at = now()`)
	e.Notify(bg)
	if len(sink.bodies) != 2 || !strings.Contains(sink.bodies[1], "/bot123:SECRET/sendMessage") || !strings.Contains(sink.bodies[1], "[WARNING] s1 cpu") {
		t.Fatal(sink.bodies)
	}

	// Recovery: one dip below the threshold resolves and notifies.
	e.exec(t, `DELETE FROM host_samples`)
	ingest(cpu(time.Now(), 10))
	e.evaluate(t, start.Add(7*time.Minute))
	if open() != 0 {
		t.Fatal("not resolved")
	}
	e.Notify(bg)
	if len(sink.bodies) != 3 || !strings.Contains(sink.bodies[2], "RECOVERED") {
		t.Fatal(sink.bodies)
	}

	// Maintenance suppresses notifications; an alert outliving the window is then announced.
	window := `{"name":"patching","server_id":` + strconv.FormatInt(id, 10) + `,"starts_at":"` + start.Add(-time.Hour).Format(time.RFC3339) + `","ends_at":"` + start.Add(time.Hour).Format(time.RFC3339) + `"}`
	want(t, call(e.h, "POST", "/api/maintenance", window, e.operator), 204)
	e.exec(t, `DELETE FROM host_samples`)
	ingest(cpu(time.Now(), 99))
	e.evaluate(t, start.Add(8*time.Minute))
	e.evaluate(t, start.Add(14*time.Minute))
	if open() != 1 || !scalar[bool](t, e, `SELECT suppressed FROM alert_events WHERE resolved_at IS NULL`) {
		t.Fatal("want one suppressed alert")
	}
	e.Notify(bg)
	if len(sink.bodies) != 3 {
		t.Fatal("notified during maintenance")
	}
	e.exec(t, `DELETE FROM maintenance_windows`)
	e.evaluate(t, start.Add(15*time.Minute))
	e.Notify(bg)
	if len(sink.bodies) != 4 {
		t.Fatal("not announced after maintenance")
	}

	// Disabling the rule closes its alerts.
	e.exec(t, `UPDATE alert_rules SET enabled = false`)
	e.evaluate(t, start.Add(16*time.Minute))
	if open() != 0 {
		t.Fatal("left open")
	}
}

func TestDefaultRulesAllSources(t *testing.T) {
	e := newEnv(t)
	id, ingest := e.server(t, "s1")
	ingest(cpu(time.Now(), 5))
	want(t, call(e.h, "POST", "/api/services", `{"server_id":1,"unit":"nginx"}`, e.operator), 204)
	want(t, call(e.h, "POST", "/api/services", `{"server_id":1,"unit":"--help"}`, e.operator), 400)
	want(t, call(e.h, "POST", "/api/services", `{"server_id":1,"unit":"a;rm -rf /"}`, e.operator), 400)
	res := ingest()
	if len(res.Services) != 1 || res.Services[0] != "nginx.service" {
		t.Fatal(res.Services)
	}
	body, _ := json.Marshal(wire.Batch{Services: []wire.ServiceStatus{{Unit: "nginx.service", ActiveState: "failed", SubState: "failed"}, {Unit: "unasked.service", ActiveState: "active"}}})
	want(t, call(e.h, "POST", "/api/agent/metrics", string(body), nil, "Authorization", "Bearer s1"), 200)
	e.exec(t, `UPDATE servers SET last_heartbeat_at = now() - interval '1 hour' WHERE id = $1`, id)
	e.evaluate(t, time.Now())
	got := scalar[string](t, e, `SELECT string_agg(r.name || '/' || e.series, ', ' ORDER BY r.name, e.series) FROM alert_events e JOIN alert_rules r ON r.id = e.rule_id`)
	// "Disk filling up" is at 90 %; CPU and memory rules need time or are fine.
	if got != "Disk filling up//, Server offline/, Service down/nginx.service" {
		t.Fatal(got)
	}
}

func TestEndpointChecks(t *testing.T) {
	e := newEnv(t)
	ok := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(503)
		}
	}))
	defer ok.Close()
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	defer listener.Close()
	e.CheckRoots = x509.NewCertPool()
	e.CheckRoots.AddCert(ok.Certificate())

	add := func(name, kind, target string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"name": name, "kind": kind, "target": target, "interval_seconds": 60, "timeout_ms": 2000, "enabled": true})
		want(t, call(e.h, "POST", "/api/endpoints", string(body), e.operator), 204)
	}
	add("good", "http", ok.URL)
	add("bad-status", "http", ok.URL+"/fail")
	add("port", "tcp", listener.Addr().String())
	add("metadata", "http", "http://169.254.169.254/latest/meta-data/")
	for _, target := range []string{"file:///etc/passwd", "http://user:pw@example.com", "gopher://x"} {
		want(t, call(e.h, "POST", "/api/endpoints", `{"name":"x","kind":"http","target":"`+target+`","interval_seconds":60,"timeout_ms":2000}`, e.operator), 400)
	}
	result := func(name string) string {
		return scalar[string](t, e, `SELECT r.up::text || ' ' || COALESCE(r.status_code, 0) || ' ' || COALESCE(r.error, '') FROM endpoint_results r
			JOIN endpoint_monitors m ON m.id = r.monitor_id WHERE m.name = $1 ORDER BY r.ts DESC LIMIT 1`, name)
	}

	// Loopback is refused unless explicitly allowed.
	if err := e.RunChecks(bg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result("good"), "blocked") || !strings.Contains(result("port"), "blocked") {
		t.Fatal(result("good"), result("port"))
	}
	e.AllowLoopbackChecks = true
	e.exec(t, `DELETE FROM endpoint_results`)
	e.RunChecks(bg)
	e.RunChecks(bg) // not due again
	if n := scalar[int](t, e, `SELECT count(*)::int FROM endpoint_results`); n != 4 {
		t.Fatal("results", n)
	}
	for name, prefix := range map[string]string{"good": "true 200", "bad-status": "false 503", "port": "true 0", "metadata": "false 0"} {
		if !strings.HasPrefix(result(name), prefix) {
			t.Error(name, result(name))
		}
	}
	if !strings.Contains(result("metadata"), "blocked") {
		t.Error("metadata address not blocked:", result("metadata"))
	}
	if !scalar[bool](t, e, `SELECT r.cert_expires_at > now() FROM endpoint_results r JOIN endpoint_monitors m ON m.id = r.monitor_id WHERE m.name = 'good'`) {
		t.Error("no certificate expiry")
	}
	if err := e.Rollup(bg); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"1h", "30d"} {
		var out []series
		e.get(t, "/api/endpoints/1/history?range="+r, &out)
		if len(out) != 1 || len(out[0].Points) == 0 {
			t.Fatal(r, out)
		}
	}
	e.get(t, "/api/endpoints", nil)
}

// TestEmail talks to a minimal SMTP server.
func TestEmail(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		in := bufio.NewReader(c)
		var log strings.Builder
		io.WriteString(c, "220 hi\r\n")
		data := false
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				break
			}
			log.WriteString(line)
			switch {
			case data:
				if line == ".\r\n" {
					data = false
					io.WriteString(c, "250 ok\r\n")
				}
			case strings.HasPrefix(line, "DATA"):
				data = true
				io.WriteString(c, "354 go\r\n")
			case strings.HasPrefix(line, "QUIT"):
				io.WriteString(c, "221 bye\r\n")
				got <- log.String()
				return
			default:
				io.WriteString(c, "250 ok\r\n")
			}
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	cfg := channelConfig{Host: "127.0.0.1", Port: port, From: "mon@example.com", To: []string{"ops@example.com"}}
	if err := (&API{}).send(bg, "email", cfg, "Disk full\r\nBcc: evil@example.com", "body"); err != nil {
		t.Fatal(err)
	}
	msg := <-got
	if !strings.Contains(msg, "RCPT TO:<ops@example.com>") || !strings.Contains(msg, "body") || strings.Contains(msg, "\r\nBcc:") {
		t.Fatal(msg)
	}
}

func TestEventStream(t *testing.T) {
	e := newEnv(t)
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/api/events", nil)
	req.AddCookie(e.viewer)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	in := bufio.NewReader(res.Body)
	line := func() string {
		s, _ := in.ReadString('\n')
		return s
	}
	line()
	line() // retry hint
	_, ingest := e.server(t, "s1")
	ingest(cpu(time.Now(), 1))
	if got := line(); got != `data: {"type":"server","server_id":1}`+"\n" {
		t.Fatalf("got %q", got)
	}
	line()
	e.Close()
	if _, err := in.ReadString('\n'); err != io.EOF {
		t.Fatal("stream not closed:", err)
	}
}

// The server registers more routes when the UI and a release are present.
func TestUIAndInstaller(t *testing.T) {
	a, _ := setup(t)
	a.UI = fstest.MapFS{"index.html": {Data: []byte("<title>ui</title>")}}
	a.AgentDir, a.PublicURL = t.TempDir(), "https://mon.example.com"
	h := a.Handler()
	if w := call(h, "GET", "/", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "<title>ui") || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatal(w.Code, w.Body)
	}
	want(t, call(h, "GET", "/api/nope", "", nil), 404)
	if w := call(h, "GET", "/uninstall.sh", "", nil); w.Code != 200 || !strings.HasSuffix(w.Body.String(), "\nmain --uninstall\n") {
		t.Fatal("uninstall script:", w.Code)
	}
	want(t, call(h, "GET", "/install.sh", "", nil), 503) // no release yet
	os.WriteFile(filepath.Join(a.AgentDir, "release.pub"), []byte("PEM"), 0o644)
	if w := call(h, "GET", "/install.sh", "", nil); w.Code != 200 || strings.Contains(w.Body.String(), "@@") {
		t.Fatal(w.Code)
	}
	want(t, call(h, "GET", "/download/agent-linux-amd64", "", nil), 404)
	want(t, call(h, "GET", "/download/release.pub", "", nil), 404) // only binaries and signatures are served
}

func TestHealthReport(t *testing.T) {
	e := newEnv(t)
	id, _ := e.server(t, "s1")
	send := func(health string, status int) {
		t.Helper()
		want(t, call(e.h, "POST", "/api/agent/metrics", `{"health":`+health+`}`, nil, "Authorization", "Bearer s1"), status)
	}
	send(`{"firewall":"ufw","firewall_active":true,"public_ports":[22],"databases":[]}`, 200)
	send(`{"firewall":"`+strings.Repeat("x", 200)+`"}`, 400)
	for _, path := range []string{"/api/health", fmt.Sprintf("/api/servers/%d", id)} {
		w := call(e.h, "GET", path, "", e.viewer)
		want(t, w, 200)
		if body := w.Body.String(); !strings.Contains(body, "ufw") || !strings.Contains(body, "checked_at") {
			t.Fatal(path, body)
		}
	}
	want(t, call(e.h, "GET", "/api/health", "", nil), 401)
}

func TestKnownDownEndpoint(t *testing.T) {
	e := newEnv(t)
	id, _ := e.server(t, "s1")
	e.exec(t, `INSERT INTO endpoint_monitors (server_id, name, kind, target) VALUES ($1, 'app', 'tcp', 'example.com:1')`, id)
	monitor := scalar[int64](t, e, `SELECT id FROM endpoint_monitors WHERE name = 'app'`)
	e.exec(t, `INSERT INTO alert_events (rule_id, server_id, series, severity, summary, value)
		SELECT id, $1, 'app', 'critical', 'down', 0 FROM alert_rules WHERE metric = 'endpoint.up' LIMIT 1`, id)
	open := func() int64 {
		return scalar[int64](t, e, `SELECT count(*) FROM alert_events WHERE resolved_at IS NULL`)
	}
	path := fmt.Sprintf("/api/endpoints/%d/known-down", monitor)
	want(t, call(e.h, "PUT", path, `{"known_down":true}`, e.viewer), 403)
	if open() != 1 {
		t.Fatal("alert not open")
	}
	want(t, call(e.h, "PUT", path, `{"known_down":true}`, e.operator), 204)
	if open() != 0 {
		t.Fatal("alert still open")
	}
	if err := e.ensurePartitions(context.Background(), time.Now(), []string{"endpoint_results"}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO endpoint_results (monitor_id, ts, up) VALUES ($1, now(), false)`, monitor)
	e.evaluate(t, time.Now())
	if open() != 0 {
		t.Fatal("muted endpoint raised an alert")
	}
}

func TestSSHLoginNotification(t *testing.T) {
	e := newEnv(t)
	id, _ := e.server(t, "s1")
	e.exec(t, `INSERT INTO notification_channels (name, kind, min_severity, config_encrypted) VALUES ('c', 'telegram', 'critical', 'x')`)
	body := `{"logins":[{"at":"` + time.Now().UTC().Format(time.RFC3339Nano) + `","user":"root","ip":"203.0.113.5","method":"publickey"}]}`
	for range 2 { // a retried batch must not notify twice
		want(t, call(e.h, "POST", "/api/agent/metrics", body, nil, "Authorization", "Bearer s1"), 200)
	}
	if n := scalar[int64](t, e, `SELECT count(*) FROM alert_notifications`); n != 1 {
		t.Fatal("notifications:", n)
	}
	w := call(e.h, "GET", "/api/alerts?state=all", "", e.viewer)
	want(t, w, 200)
	if !strings.Contains(w.Body.String(), "SSH login: root from 203.0.113.5") {
		t.Fatal(w.Body.String())
	}
	if s := scalar[string](t, e, fmt.Sprintf(`SELECT status FROM server_overview WHERE id = %d`, id)); s != "online" {
		t.Fatal("login changed the server status:", s)
	}
}

func TestWhatsAppChannel(t *testing.T) {
	e := newEnv(t)
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Header.Get("Authorization")+" "+string(b))
	}))
	defer srv.Close()
	e.WhatsAppURL, e.WhatsAppToken = srv.URL, "tok"
	want(t, call(e.h, "POST", "/api/channels", `{"name":"wa","kind":"whatsapp","enabled":true,"min_severity":"warning","config":{"to":["+94 77 123 4567","94711234567"]}}`, e.admin), 204)
	want(t, call(e.h, "POST", "/api/channels", `{"name":"bad","kind":"whatsapp","min_severity":"warning","config":{"to":["abc"]}}`, e.admin), 400)
	id := scalar[int](t, e, `SELECT id::int FROM notification_channels WHERE name = 'wa'`)
	want(t, call(e.h, "POST", fmt.Sprintf("/api/channels/%d/test", id), "", e.admin), 204)
	if len(got) != 2 || !strings.HasPrefix(got[0], "Bearer tok ") || !strings.Contains(got[0], "+94 77 123 4567") || !strings.Contains(got[1], "94711234567") {
		t.Fatalf("sidecar calls: %q", got)
	}
}

func TestWhatsAppRecipientsChooseWhatTheyGet(t *testing.T) {
	e := newEnv(t)
	body := func(name, number string, crit, warn, rec, logins bool) string {
		return fmt.Sprintf(`{"name":%q,"number":%q,"enabled":true,"critical":%t,"warning":%t,"recovery":%t,"logins":%t}`, name, number, crit, warn, rec, logins)
	}
	want(t, call(e.h, "POST", "/api/recipients", body("alice", "+94771111111", true, true, true, false), e.admin), 204)
	want(t, call(e.h, "POST", "/api/recipients", body("bob", "+94 72 222 2222", true, false, false, true), e.admin), 204)
	want(t, call(e.h, "POST", "/api/recipients", body("dup", "94771111111", true, true, true, true), e.admin), 409)
	want(t, call(e.h, "POST", "/api/recipients", body("bad", "abc", true, true, true, true), e.admin), 400)
	want(t, call(e.h, "POST", "/api/recipients", body("op", "+94773333333", true, true, true, true), e.operator), 403)
	count := func(severity, kind string) int {
		n, err := e.recipientNumbers(bg, severity, kind)
		if err != nil {
			t.Fatal(err)
		}
		return len(n)
	}
	for _, c := range []struct {
		severity, kind string
		n              int
	}{{"critical", "firing", 2}, {"warning", "firing", 1}, {"info", "firing", 1}, {"critical", "recovery", 1}} {
		if got := count(c.severity, c.kind); got != c.n {
			t.Errorf("%s %s: %d recipients, want %d", c.severity, c.kind, got, c.n)
		}
	}
	if got := withRecipients([]string{"+94 77 111 1111"}, []string{"+94771111111", "+94722222222"}); len(got) != 2 {
		t.Errorf("duplicates not removed: %v", got)
	}
}

func TestAPIKeys(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `UPDATE users SET role = 'superadmin' WHERE email = 'admin@example.com'`) // only a superadmin manages keys
	viewerID := scalar[int](t, e, `SELECT id::int FROM users WHERE role = 'viewer' LIMIT 1`)
	w := call(e.h, "POST", "/api/keys", fmt.Sprintf(`{"user_id":%d,"name":"claude"}`, viewerID), e.admin)
	want(t, w, 200)
	var out struct{ Token string }
	json.Unmarshal(w.Body.Bytes(), &out)
	if !strings.HasPrefix(out.Token, "mk_") {
		t.Fatalf("token %q", out.Token)
	}
	bearer := func(method, path, token string) int {
		return call(e.h, method, path, "", nil, "Authorization", "Bearer "+token).Code
	}
	if c := bearer("GET", "/api/servers", out.Token); c != 200 {
		t.Fatalf("key rejected: %d", c)
	}
	if c := bearer("DELETE", "/api/servers/1", out.Token); c != 403 { // a viewer key can only read
		t.Fatalf("viewer key wrote: %d", c)
	}
	if c := bearer("GET", "/api/servers", "mk_wrong"); c != 401 {
		t.Fatalf("bad key: %d", c)
	}
	if strings.Contains(string(scalar[[]byte](t, e, `SELECT token_hash FROM api_keys`)), out.Token) {
		t.Fatal("key stored in the clear")
	}
	want(t, call(e.h, "POST", "/api/keys", fmt.Sprintf(`{"user_id":%d,"name":"x"}`, viewerID), e.operator), 403)
	if strings.Contains(call(e.h, "GET", "/api/keys", "", e.admin).Body.String(), out.Token) {
		t.Fatal("list returns the key")
	}
	e.exec(t, `UPDATE users SET disabled = true WHERE id = $1`, viewerID)
	if c := bearer("GET", "/api/servers", out.Token); c != 401 {
		t.Fatalf("disabled user's key still works: %d", c)
	}
	e.exec(t, `UPDATE users SET disabled = false WHERE id = $1`, viewerID)
	id := scalar[int](t, e, `SELECT id::int FROM api_keys`)
	want(t, call(e.h, "DELETE", fmt.Sprintf("/api/keys/%d", id), "", e.admin), 204)
	if c := bearer("GET", "/api/servers", out.Token); c != 401 {
		t.Fatalf("revoked key works: %d", c)
	}
}

// An open endpoint alert is matched to its endpoint by server and name, so editing either must carry the alert along.
func TestEndpointEditKeepsOpenAlertResolvable(t *testing.T) {
	e := newEnv(t)
	id, _ := e.server(t, "s1")
	e.exec(t, `DELETE FROM alert_events`)
	e.exec(t, `INSERT INTO alert_rules (name, metric, comparator, threshold, for_seconds, interval_seconds, severity, enabled)
		VALUES ('ep down', 'endpoint.up', '<', 1, 0, 10, 'critical', true)`)
	want(t, call(e.h, "POST", "/api/endpoints", `{"name":"shop","kind":"tcp","target":"127.0.0.1:1","interval_seconds":60,"timeout_ms":1000,"enabled":true}`, e.operator), 204)
	mon := scalar[int](t, e, `SELECT id::int FROM endpoint_monitors WHERE name = 'shop'`)
	e.exec(t, `INSERT INTO alert_events (rule_id, server_id, series, severity, summary)
		SELECT id, NULL, 'shop', 'critical', 'down' FROM alert_rules WHERE name = 'ep down'`)
	body := fmt.Sprintf(`{"server_id":%d,"name":"shop2","kind":"tcp","target":"127.0.0.1:1","interval_seconds":60,"timeout_ms":1000,"enabled":true}`, id)
	want(t, call(e.h, "PUT", fmt.Sprintf("/api/endpoints/%d", mon), body, e.operator), 204)
	if got := scalar[string](t, e, `SELECT series || ':' || server_id FROM alert_events WHERE resolved_at IS NULL`); got != fmt.Sprintf("shop2:%d", id) {
		t.Fatalf("alert not moved with its endpoint: %q", got)
	}
}

func TestSuperAdmin(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `UPDATE users SET role = 'superadmin' WHERE email = 'viewer@example.com'`) // reuse an account as the superadmin
	super := login(t, e.h, "viewer@example.com", password)
	e.exec(t, `INSERT INTO users (email, password_hash, role, hidden) VALUES ('claude-mcp@monitor.local', 'x', 'operator', true)`)
	list := func(c *http.Cookie) string { return call(e.h, "GET", "/api/users", "", c).Body.String() }
	if strings.Contains(list(e.admin), "claude-mcp") || !strings.Contains(list(super), "claude-mcp") {
		t.Fatal("the hidden MCP user must be visible to a superadmin only")
	}
	if !strings.Contains(list(e.admin), "viewer@example.com") {
		t.Fatal("admins must still see the superadmin")
	}
	mcpID := scalar[int](t, e, `SELECT id::int FROM users WHERE hidden`)
	superID := scalar[int](t, e, `SELECT id::int FROM users WHERE role = 'superadmin'`)
	want(t, call(e.h, "PATCH", fmt.Sprintf("/api/users/%d", mcpID), `{"disabled":true}`, e.admin), 404)
	want(t, call(e.h, "PATCH", fmt.Sprintf("/api/users/%d", superID), `{"role":"viewer"}`, e.admin), 403)
	want(t, call(e.h, "PATCH", fmt.Sprintf("/api/users/%d", mcpID), `{"role":"superadmin"}`, e.admin), 404)
	want(t, call(e.h, "POST", "/api/users", `{"email":"s2@example.com","password":"`+password+`","role":"superadmin"}`, e.admin), 403)
	want(t, call(e.h, "GET", "/api/keys", "", e.admin), 403)
	want(t, call(e.h, "GET", "/api/keys", "", super), 200)
	want(t, call(e.h, "POST", "/api/users", `{"email":"s2@example.com","password":"`+password+`","role":"superadmin"}`, super), 201)
	want(t, call(e.h, "GET", "/api/settings", "", super), 200)         // everything an admin can see
	want(t, call(e.h, "GET", "/api/channels", "", super), 200)
}

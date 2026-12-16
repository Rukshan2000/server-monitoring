package api

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"monitor/internal/agent"
	"monitor/internal/wire"
)

func sample(ts time.Time) wire.Sample {
	return wire.Sample{TS: ts, CPU: wire.CPU{Usage: 12.5, Load1: 1}, Memory: wire.Memory{Total: 1 << 40, Used: 5},
		Disks:     []wire.Disk{{Mount: "/", Device: "/dev/sda1", FSType: "ext4", Total: 100, ReadBytes: 7}},
		Net:       []wire.Iface{{Name: "eth0", RxBytes: 3}},
		TCPStates: map[string]int{"listen": 2}, ProcessCount: 1,
		Processes: []wire.Process{{PID: 1, Name: "init"}}}
}

func count(t *testing.T, a *API, table string) (n int) {
	t.Helper()
	if err := a.DB.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func createServer(t *testing.T, h http.Handler, admin *http.Cookie, name string) enrollment {
	t.Helper()
	w := call(h, "POST", "/api/servers", `{"name":"`+name+`"}`, admin)
	want(t, w, 201)
	var e enrollment
	json.Unmarshal(w.Body.Bytes(), &e)
	return e
}

// TestAgentEndToEnd drives the real agent client against the real handler over TLS.
func TestAgentEndToEnd(t *testing.T) {
	a, h := setup(t)
	admin := login(t, h, "admin@example.com", password)
	viewer := login(t, h, "viewer@example.com", password)
	want(t, call(h, "POST", "/api/servers", `{"name":"web1"}`, viewer), 403)
	e := createServer(t, h, admin, "web1")
	want(t, call(h, "POST", "/api/servers", `{"name":"web1"}`, admin), 409)

	var mode atomic.Int32 // 0 up, 1 down, 2 stores the batch but loses the reply
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			w.WriteHeader(502)
		case 2:
			h.ServeHTTP(httptest.NewRecorder(), r)
			w.WriteHeader(502)
		default:
			h.ServeHTTP(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := agent.DefaultConfig()
	cfg.ServerURL, cfg.QueueDir, cfg.CAFile = srv.URL, filepath.Join(dir, "q"), filepath.Join(dir, "ca.pem")
	os.WriteFile(cfg.CAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600)

	ctx := context.Background()
	info := wire.SystemInfo{Hostname: "web1.local"}
	if _, err := agent.Enroll(ctx, cfg, "wrong", info); err == nil {
		t.Fatal("bad enrollment token accepted")
	}
	cfg, err := agent.Enroll(ctx, cfg, e.Token, info)
	if err != nil || cfg.Token == "" {
		t.Fatal("enroll:", err)
	}
	if _, err := agent.Enroll(ctx, cfg, e.Token, info); err == nil {
		t.Fatal("enrollment token reused")
	}

	q, _ := agent.OpenQueue(cfg.QueueDir, 1000)
	sender, err := agent.NewSender(cfg, q, func() wire.SystemInfo { return info })
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Hour)
	n := 0
	push := func(count int) {
		for range count {
			s := sample(start.Add(time.Duration(n) * time.Second))
			if err := q.Push(&s); err != nil {
				t.Fatal(err)
			}
			n++
		}
	}
	drain := func() {
		for {
			more, err := sender.Flush(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !more {
				return
			}
		}
	}

	push(150)
	mode.Store(1)
	if _, err := sender.Flush(ctx); err == nil {
		t.Fatal("want error while down")
	}
	mode.Store(2)
	if _, err := sender.Flush(ctx); err == nil {
		t.Fatal("want error when the reply is lost")
	}
	mode.Store(0)
	push(100)
	drain() // resends the first 100: no gap, no duplicate
	for _, table := range []string{"host_samples", "disk_samples", "net_samples"} {
		if got := count(t, a, table); got != 250 {
			t.Fatalf("%s has %d rows, want 250", table, got)
		}
	}
	var cpu float32
	var mem int64
	var host, proc string
	if err := a.DB.QueryRow(ctx, `SELECT h.cpu_usage, h.mem_total, s.system_info->>'hostname', p.processes->0->>'name'
		FROM host_samples h JOIN servers s ON s.id = h.server_id JOIN process_snapshots p USING (server_id)
		WHERE s.last_heartbeat_at IS NOT NULL LIMIT 1`).Scan(&cpu, &mem, &host, &proc); err != nil {
		t.Fatal(err)
	}
	if cpu != 12.5 || mem != 1<<40 || host != "web1.local" || proc != "init" {
		t.Fatal(cpu, mem, host, proc)
	}

	// One poisoned sample is dropped without losing its neighbours.
	push(2)
	bad := sample(start.Add(time.Duration(n) * time.Second))
	bad.CPU.Usage = 1e300 // does not fit the column
	q.Push(&bad)
	n++
	push(2)
	drain()
	if got := count(t, a, "host_samples"); got != 254 {
		t.Fatalf("rows = %d, want 254", got)
	}
	if names, _, _ := q.Peek(10); len(names) != 0 {
		t.Fatal("queue not drained")
	}

	// Revocation stops ingestion; the data stays queued.
	want(t, call(h, "POST", "/api/servers/"+strconv.FormatInt(e.ID, 10)+"/revoke", "", admin), 204)
	push(1)
	if _, err := sender.Flush(ctx); err == nil {
		t.Fatal("revoked token accepted")
	}
	if names, _, _ := q.Peek(10); len(names) != 1 {
		t.Fatal("sample lost after revocation")
	}

	// Re-enrolling restores delivery with a new token.
	w := call(h, "POST", "/api/servers/"+strconv.FormatInt(e.ID, 10)+"/enrollment", "", admin)
	want(t, w, 201)
	var again enrollment
	json.Unmarshal(w.Body.Bytes(), &again)
	old := cfg.Token
	if cfg, err = agent.Enroll(ctx, cfg, again.Token, info); err != nil || cfg.Token == old {
		t.Fatal("re-enroll:", err)
	}
	sender, _ = agent.NewSender(cfg, q, func() wire.SystemInfo { return info })
	drain()
	want(t, call(h, "GET", "/api/servers", "", viewer), 200)
	want(t, call(h, "POST", "/api/servers/999/revoke", "", admin), 404)
}

func TestIngestLimits(t *testing.T) {
	a, h := setup(t)
	want(t, call(h, "POST", "/api/agent/metrics", `{}`, nil), 401)
	want(t, call(h, "POST", "/api/agent/metrics", `{}`, nil, "Authorization", "Bearer nope"), 401)
	admin := login(t, h, "admin@example.com", password)
	e := createServer(t, h, admin, "s")
	a.DB.Exec(context.Background(), `INSERT INTO agent_tokens (token_hash, server_id) VALUES ($1, $2)`, hashToken("tok"), e.ID)
	auth := []string{"Authorization", "Bearer tok"}
	post := func(b wire.Batch) *httptest.ResponseRecorder {
		body, _ := json.Marshal(b)
		return call(h, "POST", "/api/agent/metrics", string(body), nil, auth...)
	}

	now := time.Now()
	w := post(wire.Batch{Samples: []wire.Sample{sample(now.Add(-72 * time.Hour)), sample(now.Add(time.Hour)), sample(now), {TS: now.Add(-time.Second)}}})
	want(t, w, 200)
	var res wire.IngestResponse
	json.Unmarshal(w.Body.Bytes(), &res)
	if res.Accepted != 2 || res.Skipped != 2 || count(t, a, "host_samples") != 2 || count(t, a, "disk_samples") != 1 {
		t.Fatalf("%+v", res)
	}
	want(t, post(wire.Batch{Samples: make([]wire.Sample, wire.MaxBatch+1)}), 400)
	want(t, call(h, "POST", "/api/agent/metrics", "junk", nil, append(auth, "Content-Encoding", "gzip")...), 400)

	for range maxIngests {
		a.slots <- struct{}{}
	}
	w = post(wire.Batch{})
	want(t, w, 503)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
}

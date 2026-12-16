package api

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"monitor/internal/wire"
)

// TestLoad seeds 300 servers with 24 hours of 10-second samples and times the hot paths.
//
//	LOADTEST=1 TEST_DATABASE_URL=... go test -run TestLoad -v ./internal/api
func TestLoad(t *testing.T) {
	if os.Getenv("LOADTEST") == "" {
		t.Skip("set LOADTEST=1")
	}
	const agents = 300
	e := newEnv(t)
	e.exec(t, `INSERT INTO servers (name, last_heartbeat_at) SELECT 's' || i, now() FROM generate_series(1, 300) i`)
	for i := 1; i <= agents; i++ {
		e.exec(t, `INSERT INTO agent_tokens (token_hash, server_id) VALUES ($1, $2)`, hashToken("t"+strconv.Itoa(i)), i)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, ts := range []time.Time{now.Add(-24 * time.Hour), now} {
		if err := e.ensurePartitions(bg, ts, rawTables[:3]); err != nil {
			t.Fatal(err)
		}
	}
	timed := func(what string, f func()) {
		start := time.Now()
		f()
		t.Logf("%-38s %v", what, time.Since(start).Round(time.Millisecond))
	}
	series := `FROM generate_series(1, 300) s, generate_series($1::timestamptz - interval '24 hours', $1::timestamptz - interval '10 seconds', interval '10 seconds') t`
	timed("seed", func() {
		e.exec(t, `INSERT INTO host_samples (server_id, ts, cpu_usage, mem_total, mem_used, load1) SELECT s, t, random()*70, 1000, 500, 1 `+series, now)
		e.exec(t, `INSERT INTO disk_samples SELECT s, t, '/', 'sda1', 'ext4', 100, 40, 60, 100, 1, 1, 1, 1, 1, 1 `+series, now)
		e.exec(t, `INSERT INTO net_samples SELECT s, t, 'eth0', 1, 1, 1, 1, 0, 0, 0, 0 `+series, now)
		e.exec(t, `ANALYZE`)
	})
	t.Log("host rows", scalar[int](t, e, `SELECT count(*)::int FROM host_samples`))
	t.Log("sample storage", scalar[string](t, e, `SELECT pg_size_pretty(sum(pg_total_relation_size(c.oid))) FROM pg_class c
		WHERE c.relnamespace = current_schema()::regnamespace AND c.relname ~ '^(host|disk|net)_samples_' AND c.relkind = 'r'`))

	// 20 rounds of every agent reporting once, spread over 1 s each: ten times the real rate.
	var mu sync.Mutex
	var latencies []time.Duration
	var refused, failed int
	var wg sync.WaitGroup
	timed("6000 ingests at ~300/s", func() {
		for round := range 20 {
			for i := 1; i <= agents; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					body, _ := json.Marshal(wire.Batch{Version: "1", Samples: []wire.Sample{sample(now.Add(time.Duration(round) * time.Millisecond))}})
					start := time.Now()
					w := call(e.h, "POST", "/api/agent/metrics", string(body), nil, "Authorization", "Bearer t"+strconv.Itoa(i))
					mu.Lock()
					defer mu.Unlock()
					switch w.Code {
					case 200:
						latencies = append(latencies, time.Since(start))
					case 503:
						refused++
					default:
						failed++
					}
				}()
				time.Sleep(3 * time.Millisecond)
			}
		}
		wg.Wait()
	})
	slices.Sort(latencies)
	t.Logf("accepted %d, pushed back %d, failed %d; p50 %v p99 %v", len(latencies), refused, failed,
		latencies[len(latencies)/2].Round(time.Millisecond), latencies[len(latencies)*99/100].Round(time.Millisecond))
	if failed > 0 {
		t.Error("ingest errors")
	}

	timed("rollup of 300 live servers", func() {
		if err := e.Rollup(bg); err != nil {
			t.Fatal(err)
		}
	})
	timed("one alert evaluation, all default rules", func() { e.evaluate(t, time.Now()) })
	timed("server list", func() { e.get(t, "/api/servers", nil) })
	timed("overview", func() { e.get(t, "/api/overview", nil) })
	timed("server history 1h", func() { e.get(t, "/api/servers/7/history?range=1h&metric=cpu.usage,disk.usage,net.rx", nil) })
	timed("offline check", func() { scalar[int](t, e, `SELECT count(*)::int FROM server_overview WHERE status = 'offline'`) })
}

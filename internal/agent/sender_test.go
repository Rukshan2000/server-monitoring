package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"monitor/internal/wire"
)

func TestQueueBoundedOrderedAndSurvivesCorruption(t *testing.T) {
	dir := t.TempDir()
	q, err := OpenQueue(dir, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if err := q.Push(&wire.Sample{TS: time.Unix(int64(1000+i), 0), ProcessCount: i}); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "00000000000000000001.json"), []byte("{trunc"), 0o600)
	q, _ = OpenQueue(dir, 3) // as after a restart
	names, samples, err := q.Peek(10)
	if err != nil || len(samples) != 3 || samples[0].ProcessCount != 2 || samples[2].ProcessCount != 4 {
		t.Fatalf("got %+v, %v", samples, err)
	}
	q.Remove(names)
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatal("files left", left)
	}
}

func TestBackoff(t *testing.T) {
	for failures, ceiling := range map[int]time.Duration{1: time.Second, 4: 8 * time.Second, 9: 256 * time.Second, 10: maxBackoff, 1000: maxBackoff} {
		for range 100 {
			if d := backoff(failures); d < ceiling/2 || d > ceiling {
				t.Fatalf("backoff(%d) = %v, want %v..%v", failures, d, ceiling/2, ceiling)
			}
		}
	}
}

func TestConfig(t *testing.T) {
	c := DefaultConfig()
	for url, ok := range map[string]bool{"https://m.example.com": true, "http://127.0.0.1:8080": true,
		"http://localhost": true, "http://m.example.com": false, "ftp://x": false, "": false} {
		c.ServerURL = url
		if (c.validate() == nil) != ok {
			t.Errorf("%q: %v", url, c.validate())
		}
	}
	c.ServerURL, c.Token = "https://m.example.com", "secret"
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatal("config mode", st.Mode())
	}
	got, err := LoadConfig(path)
	if err != nil || got != c {
		t.Fatalf("%+v, %v", got, err)
	}
}

// Command agent collects host metrics. Until ingestion exists it prints them as JSON lines.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"monitor/internal/agent"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	interval := flag.Duration("interval", 10*time.Second, "collection interval (5s to 1h)")
	once := flag.Bool("once", false, "print system information and one sample, then exit")
	flag.Parse()
	if *interval < 5*time.Second || *interval > time.Hour {
		slog.Error("interval out of range", "interval", interval.String())
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	c := agent.New()
	out := json.NewEncoder(os.Stdout)
	collect := func() bool {
		s, err := c.Collect()
		if err != nil {
			slog.Warn("collection incomplete", "err", err)
		}
		if s == nil {
			return false
		}
		if err := out.Encode(s); err != nil {
			slog.Error("write failed", "err", err)
			return false
		}
		return true
	}

	c.Collect() // prime the rate counters
	if *once {
		time.Sleep(time.Second)
		out.Encode(c.SystemInfo())
		if !collect() {
			os.Exit(1)
		}
		return
	}
	slog.Info("agent started", "interval", interval.String())
	tick := time.NewTicker(*interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			slog.Info("agent stopped")
			return
		case <-tick.C:
			collect()
		}
	}
}

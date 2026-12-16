// Command agent collects host metrics and sends them to the monitoring server.
//
//	agent enroll -server https://monitor.example.com   (token in MONITOR_TOKEN)
//	agent run
//	agent once
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"monitor/internal/agent"
)

const defaultConfig = "/etc/monitor-agent/config.json"

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cmd, args := "", os.Args[1:]
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "enroll":
		err = enroll(ctx, args)
	case "run":
		err = run(ctx, args)
	case "once":
		err = once()
	case "update":
		err = update(ctx, args)
	case "version":
		fmt.Println(agent.Version)
	default:
		fmt.Fprintln(os.Stderr, "usage: agent enroll|run|once|update|version [flags]")
		os.Exit(2)
	}
	if err != nil {
		slog.Error(cmd+" failed", "err", err)
		os.Exit(1)
	}
}

func enroll(ctx context.Context, args []string) error {
	cfg := agent.DefaultConfig()
	f := flag.NewFlagSet("enroll", flag.ExitOnError)
	path := f.String("config", defaultConfig, "config file to write")
	f.StringVar(&cfg.ServerURL, "server", "", "monitoring server URL")
	token := f.String("token", os.Getenv("MONITOR_TOKEN"), "enrollment token; prefer MONITOR_TOKEN, flags are visible in ps")
	f.StringVar(&cfg.QueueDir, "queue-dir", cfg.QueueDir, "where unsent samples are kept")
	f.StringVar(&cfg.CAFile, "ca-file", "", "extra trusted certificate authority (PEM)")
	f.BoolVar(&cfg.InsecureHTTP, "insecure-http", false, "allow plain HTTP; the token can be intercepted")
	interval := f.Duration("interval", time.Duration(cfg.Interval), "collection interval (5s to 1h)")
	f.Parse(args)
	cfg.Interval = agent.Duration(*interval)
	if *token == "" {
		return errors.New("no enrollment token")
	}
	// Fail on an unwritable config before the single-use token is spent.
	if err := (agent.Config{}).Save(*path); err != nil {
		return err
	}
	cfg, err := agent.Enroll(ctx, cfg, *token, agent.New().SystemInfo())
	if err != nil {
		os.Remove(*path)
		return err
	}
	if err := cfg.Save(*path); err != nil {
		return err
	}
	slog.Info("enrolled", "config", *path)
	return nil
}

func run(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("run", flag.ExitOnError)
	path := f.String("config", defaultConfig, "config file")
	f.Parse(args)
	cfg, err := agent.LoadConfig(*path)
	if err != nil {
		return err
	}
	queue, err := agent.OpenQueue(cfg.QueueDir, cfg.QueueMax)
	if err != nil {
		return err
	}
	// The sender has its own collector: SystemInfo must not race with Collect.
	sender, err := agent.NewSender(cfg, queue, agent.New().SystemInfo)
	if err != nil {
		return err
	}
	sender.Health = agent.New().Health
	sender.Logins = agent.Logins
	sender.LoginsFile = filepath.Join(filepath.Dir(cfg.QueueDir), "logins.since")
	wake := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sender.Run(ctx, wake)
	}()

	collector := agent.New()
	collector.Collect() // prime the rate counters
	slog.Info("agent started", "version", agent.Version, "interval", time.Duration(cfg.Interval).String())
	tick := time.NewTicker(time.Duration(cfg.Interval))
	defer tick.Stop()
	for {
		select {
		case d := <-sender.Interval:
			slog.Info("interval changed by server", "interval", d.String())
			tick.Reset(d)
		case <-ctx.Done():
			<-done
			slog.Info("agent stopped")
			return nil
		case <-tick.C:
			sample, err := collector.Collect()
			if err != nil {
				slog.Warn("collection incomplete", "err", err)
			}
			if sample == nil {
				continue
			}
			if err := queue.Push(sample); err != nil {
				slog.Error("cannot queue sample", "err", err)
			}
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
}

// update installs a newer signed release. It runs as root from a timer, apart from the agent itself.
func update(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("update", flag.ExitOnError)
	path := f.String("config", defaultConfig, "config file")
	keyPath := f.String("key", "/usr/local/share/monitor-agent/release.pub", "release public key, writable by root only")
	f.Parse(args)
	cfg, err := agent.LoadConfig(*path)
	if err != nil {
		return err
	}
	key, err := os.ReadFile(*keyPath)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	updated, err := agent.Update(ctx, cfg, key, self)
	if err != nil || !updated {
		return err
	}
	slog.Info("updated, restarting")
	return exec.CommandContext(ctx, "systemctl", "try-restart", "monitor-agent.service").Run()
}

// once prints system information and one sample, without needing a server.
func once() error {
	c := agent.New()
	c.Collect()
	time.Sleep(time.Second)
	sample, err := c.Collect()
	if err != nil {
		slog.Warn("collection incomplete", "err", err)
	}
	if sample == nil {
		return errors.New("nothing collected")
	}
	out := json.NewEncoder(os.Stdout)
	return errors.Join(out.Encode(c.SystemInfo()), out.Encode(sample))
}

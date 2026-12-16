package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"time"

	"monitor/internal/wire"
)

const (
	minBackoff  = time.Second
	maxBackoff  = 5 * time.Minute
	systemEvery = time.Hour
	healthEvery = 10 * time.Minute
)

type statusError struct {
	code       int
	message    string
	retryAfter time.Duration
}

func (e *statusError) Error() string { return fmt.Sprintf("server returned %d %s", e.code, e.message) }

func post(ctx context.Context, client *http.Client, url, token string, compress bool, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if compress {
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		z.Write(body)
		if err := z.Close(); err != nil {
			return err
		}
		body = buf.Bytes()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if compress {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	reply := io.LimitReader(res.Body, 64<<10)
	if res.StatusCode/100 != 2 {
		var e struct{ Error string }
		json.NewDecoder(reply).Decode(&e)
		secs, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		return &statusError{res.StatusCode, e.Error, time.Duration(secs) * time.Second}
	}
	return json.NewDecoder(reply).Decode(out)
}

// Sender delivers queued samples to the server in order. A sample leaves the queue only
// once the server has stored it (or has rejected it as invalid).
type Sender struct {
	cfg      Config
	queue    *Queue
	client   *http.Client
	info     func() wire.SystemInfo
	infoSent time.Time
	// Health, when set, reports security and database state.
	Health     func(context.Context) *wire.Health
	healthSent time.Time
	// Logins, when set, returns SSH logins after loginsSince, which is kept in LoginsFile
	// so that logins during a restart are still reported.
	Logins      func(context.Context, time.Time) []wire.Login
	LoginsFile  string
	loginsSince time.Time
	batch       int
	units       []string // services the server wants watched
	// Interval receives the collection interval when the server changes it.
	Interval chan time.Duration
	interval time.Duration
}

func NewSender(cfg Config, q *Queue, info func() wire.SystemInfo) (*Sender, error) {
	client, err := cfg.httpClient()
	return &Sender{cfg: cfg, queue: q, client: client, info: info, batch: wire.MaxBatch,
		Interval: make(chan time.Duration, 1), interval: time.Duration(cfg.Interval)}, err
}

// Flush sends one batch. more reports whether further samples are waiting.
func (s *Sender) Flush(ctx context.Context) (more bool, err error) {
	names, samples, err := s.queue.Peek(s.batch)
	if err != nil || len(samples) == 0 {
		return false, err
	}
	batch := wire.Batch{Version: Version, Samples: samples, Services: ServiceStatuses(ctx, s.units)}
	if time.Since(s.infoSent) >= systemEvery {
		info := s.info()
		batch.System = &info
	}
	if s.Health != nil && time.Since(s.healthSent) >= healthEvery {
		batch.Health = s.Health(ctx)
	}
	if s.Logins != nil {
		if s.loginsSince.IsZero() {
			s.loginsSince = time.Now()
			if b, err := os.ReadFile(s.LoginsFile); err == nil {
				if t, err := time.Parse(time.RFC3339Nano, string(b)); err == nil && time.Since(t) < 24*time.Hour {
					s.loginsSince = t
				}
			} else if err := writeFile(s.LoginsFile, []byte(s.loginsSince.Format(time.RFC3339Nano))); err != nil {
				slog.Warn("cannot remember login position", "err", err)
			}
		}
		batch.Logins = s.Logins(ctx, s.loginsSince)
	}
	var res wire.IngestResponse
	err = post(ctx, s.client, s.cfg.ServerURL+"/api/agent/metrics", s.cfg.Token, true, batch, &res)
	var status *statusError
	if errors.As(err, &status) && (status.code == http.StatusBadRequest || status.code == http.StatusRequestEntityTooLarge) {
		// Retrying the same bytes cannot succeed. Narrow down to the bad sample and drop only that one.
		if len(samples) > 1 {
			s.batch = 1
			return true, nil
		}
		slog.Error("server rejected sample, discarding it", "ts", samples[0].TS, "err", err)
		s.queue.Remove(names)
		s.batch = wire.MaxBatch
		return true, nil
	}
	if err != nil {
		return true, err
	}
	if res.Skipped > 0 {
		slog.Warn("server skipped samples that are too old or from the future; check the clock", "count", res.Skipped)
	}
	if batch.System != nil {
		s.infoSent = time.Now()
	}
	if batch.Health != nil {
		s.healthSent = time.Now()
	}
	s.queue.Remove(names)
	if n := len(batch.Logins); n > 0 {
		s.loginsSince = batch.Logins[n-1].At
		if err := writeFile(s.LoginsFile, []byte(s.loginsSince.Format(time.RFC3339Nano))); err != nil {
			slog.Warn("cannot remember login position", "err", err)
		}
	}
	s.units = res.Services
	if d := time.Duration(res.Interval) * time.Second; d >= 5*time.Second && d <= time.Hour && d != s.interval {
		select {
		case s.Interval <- d:
			s.interval = d
		default: // the previous change has not been applied yet
		}
	}
	full := len(samples) == s.batch
	s.batch = min(wire.MaxBatch, s.batch*2)
	return full, nil
}

// backoff doubles up to maxBackoff, with jitter so that agents do not reconnect in lockstep.
func backoff(failures int) time.Duration {
	d := maxBackoff
	if failures < 10 {
		d = min(d, minBackoff<<max(0, failures-1))
	}
	return d/2 + rand.N(d/2+1)
}

// Run flushes whenever wake fires, retrying with exponential backoff until ctx ends.
func (s *Sender) Run(ctx context.Context, wake <-chan struct{}) {
	failures := 0
	for {
		more, err := s.Flush(ctx)
		if ctx.Err() != nil {
			return
		}
		var wait <-chan time.Time
		if err != nil {
			failures++
			delay := backoff(failures)
			var status *statusError
			if errors.As(err, &status) {
				if ra := status.retryAfter; ra > delay {
					delay = ra + rand.N(ra/2+1) // spread out agents told the same thing
				}
				if status.code == http.StatusUnauthorized {
					delay = maxBackoff // revoked: keep the data and wait for re-enrollment
				}
			}
			slog.Warn("send failed, will retry", "err", err, "in", delay.Round(time.Millisecond).String())
			wait = time.After(delay)
		} else {
			if failures > 0 {
				slog.Info("connection restored")
			}
			failures = 0
			if more {
				continue
			}
		}
		if wait != nil { // backing off: new samples must not cut the delay short
			select {
			case <-ctx.Done():
				return
			case <-wait:
			}
		} else {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
		}
	}
}

package api

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Run executes the background jobs until ctx ends.
func (a *API) Run(ctx context.Context) {
	var offline map[int64]bool
	var wg sync.WaitGroup
	every := func(name string, d time.Duration, job func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.NewTicker(d)
			defer t.Stop()
			for {
				if err := job(); err != nil && ctx.Err() == nil {
					slog.Error("job failed", "job", name, "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	every("rollup", 30*time.Second, func() error { return a.Rollup(ctx) })
	every("retention", time.Hour, func() error { return a.Retain(ctx, time.Now()) })
	every("alerts", 10*time.Second, func() error { return a.Evaluate(ctx, time.Now()) })
	every("notify", 5*time.Second, func() error { return a.Notify(ctx) })
	every("checks", 2*time.Second, func() error { return a.RunChecks(ctx) })
	every("offline", 10*time.Second, func() error {
		rows, _ := a.DB.Query(ctx, `SELECT id FROM server_overview WHERE status = 'offline'`)
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		now := map[int64]bool{}
		for _, id := range ids {
			now[id] = true
			if offline != nil && !offline[id] {
				a.hub.publish("status", id)
			}
		}
		offline = now
		return nil
	})
	wg.Wait()
}

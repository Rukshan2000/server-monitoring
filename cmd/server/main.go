package main

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"monitor/internal/api"
	"monitor/internal/db"
	"monitor/web"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, url) // size with ?pool_max_conns= in the URL
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	if err := bootstrapAdmin(ctx, pool); err != nil {
		return err
	}

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	var key []byte
	if v := os.Getenv("SECRET_KEY"); v != "" {
		if key, err = base64.StdEncoding.DecodeString(v); err != nil || len(key) != 32 {
			return errors.New("SECRET_KEY must be 32 bytes, base64 encoded (openssl rand -base64 32)")
		}
	}
	a := &api.API{DB: pool, TrustProxy: os.Getenv("TRUST_PROXY") == "true", SecretKey: key,
		AllowLoopbackChecks: os.Getenv("ALLOW_LOOPBACK_CHECKS") == "true",
		WhatsAppURL:         strings.TrimRight(os.Getenv("WHATSAPP_URL"), "/"), WhatsAppToken: os.Getenv("WHATSAPP_TOKEN"),
		PublicURL: strings.TrimRight(os.Getenv("PUBLIC_URL"), "/"), AgentDir: os.Getenv("AGENT_DIR"), UI: web.UI()}
	jobs := make(chan struct{})
	go func() {
		defer close(jobs)
		a.Run(ctx)
	}()
	defer func() {
		stop()
		<-jobs
	}()
	srv := &http.Server{Addr: addr, Handler: a.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	srv.RegisterOnShutdown(a.Close) // ends event streams
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", addr)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

// bootstrapAdmin creates the first admin from the environment when there are no users.
func bootstrapAdmin(ctx context.Context, pool *pgxpool.Pool) error {
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&exists); err != nil || exists {
		return err
	}
	email, password := os.Getenv("ADMIN_EMAIL"), os.Getenv("ADMIN_PASSWORD")
	if email == "" || len(password) < 12 {
		return errors.New("no users yet: set ADMIN_EMAIL and ADMIN_PASSWORD (12+ characters)")
	}
	_, err := pool.Exec(ctx, `INSERT INTO users (email, password_hash, role) VALUES ($1, $2, 'admin')`,
		email, api.HashPassword(password))
	return err
}

// Package api serves the HTTP API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type API struct {
	DB *pgxpool.Pool
	// TrustProxy takes the client IP from X-Forwarded-For. Enable only behind a reverse proxy.
	TrustProxy               bool
	logins, enrolls, ingests limiter
	slots                    chan struct{} // bounds concurrent ingests
	partitions               sync.Map      // days whose partitions exist
}

func (a *API) Handler() http.Handler {
	a.slots = make(chan struct{}, maxIngests)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("POST /api/login", a.login)
	mux.Handle("POST /api/logout", a.require("", a.logout))
	mux.Handle("GET /api/me", a.require("", a.me))
	mux.Handle("POST /api/me/password", a.require("", a.changePassword))
	mux.Handle("GET /api/users", a.require("users.manage", a.listUsers))
	mux.Handle("POST /api/users", a.require("users.manage", a.createUser))
	mux.Handle("PATCH /api/users/{id}", a.require("users.manage", a.updateUser))
	mux.Handle("GET /api/audit", a.require("audit.read", a.listAudit))
	mux.Handle("GET /api/servers", a.require("monitoring.read", a.listServers))
	mux.Handle("POST /api/servers", a.require("monitoring.write", a.createServer))
	mux.Handle("POST /api/servers/{id}/enrollment", a.require("monitoring.write", a.newEnrollment))
	mux.Handle("POST /api/servers/{id}/revoke", a.require("monitoring.write", a.revokeAgent))
	mux.HandleFunc("POST /api/agent/enroll", a.enroll)
	mux.HandleFunc("POST /api/agent/metrics", a.ingest)

	h := http.NewCrossOriginProtection().Handler(mux) // rejects cross-site writes (CSRF)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		limit := int64(64 << 10)
		if r.URL.Path == "/api/agent/metrics" {
			limit = maxCompressed
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		h.ServeHTTP(w, r)
	})
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	if err := a.DB.Ping(r.Context()); err != nil {
		fail(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	reply(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *API) clientIP(r *http.Request) string {
	if a.TrustProxy {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			return strings.TrimSpace(parts[len(parts)-1]) // the entry our proxy appended
		}
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// audit records an action. Pass the transaction making the change so both commit together.
func (a *API) audit(ctx context.Context, tx pgx.Tx, r *http.Request, userID int64, action, target string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (user_id, action, target, ip) VALUES ($1, $2, $3, $4)`,
		userID, action, target, a.clientIP(r))
	return err
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}

func internal(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	slog.Error("request failed", "err", err)
	fail(w, http.StatusInternalServerError, "internal error")
}

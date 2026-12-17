// Package api serves the HTTP API.
package api

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io/fs"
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
	TrustProxy bool
	SecretKey  []byte // 32 bytes; encrypts notification credentials
	// AllowLoopbackChecks lets endpoint monitors reach the monitoring server itself.
	AllowLoopbackChecks        bool
	CheckRoots                 *x509.CertPool // nil uses the system roots
	TelegramURL                string         // overridden in tests
	WhatsAppURL, WhatsAppToken string         // whatsapp-web.js sidecar
	PublicURL                  string         // used in install instructions
	AgentDir                   string         // holds agent binaries, signatures and the public key
	UI                         fs.FS          // built web application
	alerts                     engine
	logins, enrolls, ingests   limiter
	slots                      chan struct{} // bounds concurrent ingests
	partitions                 sync.Map      // names of partitions known to exist
	hub                        hub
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
	mux.Handle("GET /api/keys", a.require("apikeys.manage", a.listKeys))
	mux.Handle("POST /api/keys", a.require("apikeys.manage", a.createKey))
	mux.Handle("DELETE /api/keys/{id}", a.require("apikeys.manage", a.deleteByID("api_keys", "apikey.delete")))
	mux.Handle("GET /api/audit", a.require("audit.read", a.listAudit))
	read := func(pattern string, h handler) { mux.Handle(pattern, a.require("monitoring.read", h)) }
	write := func(pattern string, h handler) { mux.Handle(pattern, a.require("monitoring.write", h)) }
	admin := func(pattern string, h handler) { mux.Handle(pattern, a.require("settings.manage", h)) }

	read("GET /api/overview", a.overview)
	read("GET /api/health", a.fleetHealth)
	read("GET /api/overview/history", a.fleetHistory)
	read("GET /api/events", a.events)
	read("GET /api/servers", a.listServers)
	read("GET /api/servers/{id}", a.getServer)
	read("GET /api/servers/{id}/history", a.serverHistory)
	write("POST /api/servers", a.createServer)
	write("PUT /api/servers/{id}", a.updateServer)
	write("DELETE /api/servers/{id}", a.deleteServer)
	write("POST /api/servers/{id}/enrollment", a.newEnrollment)
	write("POST /api/servers/{id}/revoke", a.revokeAgent)

	read("GET /api/groups", a.listGroups)
	read("GET /api/tags", a.listTags)
	write("POST /api/groups", a.saveGroup)
	write("PUT /api/groups/{id}", a.saveGroup)
	write("DELETE /api/groups/{id}", a.deleteByID("server_groups", "group.delete"))

	read("GET /api/metrics", a.listMetrics)
	read("GET /api/alerts", a.listAlerts)
	read("GET /api/assignees", a.assignees)
	write("POST /api/alerts/{id}/acknowledge", a.acknowledgeAlert)
	write("POST /api/alerts/{id}/assign", a.assignAlert)
	read("GET /api/rules", a.listRules)
	write("POST /api/rules", a.saveRule)
	write("PUT /api/rules/{id}", a.saveRule)
	write("DELETE /api/rules/{id}", a.deleteByID("alert_rules", "rule.delete"))
	read("GET /api/maintenance", a.listMaintenance)
	write("POST /api/maintenance", a.createMaintenance)
	write("DELETE /api/maintenance/{id}", a.deleteByID("maintenance_windows", "maintenance.delete"))

	read("GET /api/services", a.listServices)
	write("POST /api/services", a.createService)
	write("DELETE /api/services/{id}", a.deleteByID("service_monitors", "service.delete"))
	read("GET /api/endpoints", a.listEndpoints)
	read("GET /api/endpoints/{id}/history", a.endpointHistory)
	write("POST /api/endpoints", a.saveEndpoint)
	write("PUT /api/endpoints/{id}", a.saveEndpoint)
	write("PUT /api/endpoints/{id}/known-down", a.setKnownDown)
	write("DELETE /api/endpoints/{id}", a.deleteByID("endpoint_monitors", "endpoint.delete"))

	read("GET /api/settings", a.getSettings)
	admin("PUT /api/settings", a.saveSettings)
	admin("GET /api/channels", a.listChannels)
	admin("GET /api/whatsapp", a.whatsappStatus)
	admin("GET /api/recipients", a.listRecipients)
	admin("POST /api/recipients", a.saveRecipient)
	admin("PUT /api/recipients/{id}", a.saveRecipient)
	admin("DELETE /api/recipients/{id}", a.deleteByID("whatsapp_recipients", "recipient.delete"))
	admin("POST /api/channels", a.saveChannel)
	admin("PUT /api/channels/{id}", a.saveChannel)
	admin("POST /api/channels/{id}/test", a.testChannel)
	admin("DELETE /api/channels/{id}", a.deleteByID("notification_channels", "channel.delete"))

	a.installRoutes(mux)
	mux.HandleFunc("POST /api/agent/enroll", a.enroll)
	mux.HandleFunc("POST /api/agent/metrics", a.ingest)

	h := http.NewCrossOriginProtection().Handler(mux) // rejects cross-site writes (CSRF)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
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

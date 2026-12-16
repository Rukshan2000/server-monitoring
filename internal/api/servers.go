package api

import (
	"crypto/rand"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const enrollmentTTL = time.Hour

type enrollment struct {
	ID        int64     `json:"id"`
	Token     string    `json:"enrollment_token"` // shown once; only its hash is stored
	ExpiresAt time.Time `json:"expires_at"`
}

// issueEnrollment replaces any unused enrollment token of the server.
func issueEnrollment(r *http.Request, tx pgx.Tx, serverID int64) (enrollment, error) {
	e := enrollment{ID: serverID, Token: rand.Text(), ExpiresAt: time.Now().Add(enrollmentTTL).UTC()}
	if _, err := tx.Exec(r.Context(), `DELETE FROM enrollment_tokens WHERE server_id = $1`, serverID); err != nil {
		return e, err
	}
	_, err := tx.Exec(r.Context(), `INSERT INTO enrollment_tokens (token_hash, server_id, expires_at) VALUES ($1, $2, $3)`,
		hashToken(e.Token), serverID, e.ExpiresAt)
	return e, err
}

func (a *API) createServer(w http.ResponseWriter, r *http.Request, u user) {
	var in struct{ Name string }
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 || strings.ContainsRune(in.Name, 0) {
		fail(w, http.StatusBadRequest, "name must be 1 to 100 characters")
		return
	}
	var e enrollment
	err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(r.Context(), `INSERT INTO servers (name) VALUES ($1) RETURNING id`, in.Name).Scan(&id); err != nil {
			return err
		}
		var err error
		if e, err = issueEnrollment(r, tx, id); err != nil {
			return err
		}
		return a.audit(r.Context(), tx, r, u.ID, "server.create", in.Name)
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		fail(w, http.StatusConflict, "a server with that name already exists")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	reply(w, http.StatusCreated, e)
}

// serverAction runs do on an existing server, locked, and audits it.
func (a *API) serverAction(w http.ResponseWriter, r *http.Request, u user, action string, do func(pgx.Tx, int64) error) bool {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		err = pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
			var name string
			if err := tx.QueryRow(r.Context(), `SELECT name FROM servers WHERE id = $1 FOR UPDATE`, id).Scan(&name); err != nil {
				return err
			}
			if err := do(tx, id); err != nil {
				return err
			}
			return a.audit(r.Context(), tx, r, u.ID, action, name)
		})
	}
	var num *strconv.NumError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &num):
		fail(w, http.StatusNotFound, "not found")
	case err != nil:
		internal(w, err)
	default:
		return true
	}
	return false
}

// newEnrollment issues a token to (re)install an agent. Enrolling with it rotates the agent token.
func (a *API) newEnrollment(w http.ResponseWriter, r *http.Request, u user) {
	var e enrollment
	if a.serverAction(w, r, u, "server.enrollment", func(tx pgx.Tx, id int64) (err error) {
		e, err = issueEnrollment(r, tx, id)
		return err
	}) {
		reply(w, http.StatusCreated, e)
	}
}

// revokeAgent cuts the server's agent off immediately.
func (a *API) revokeAgent(w http.ResponseWriter, r *http.Request, u user) {
	if a.serverAction(w, r, u, "agent.revoke", func(tx pgx.Tx, id int64) error {
		if _, err := tx.Exec(r.Context(), `DELETE FROM enrollment_tokens WHERE server_id = $1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `UPDATE agent_tokens SET revoked_at = now() WHERE server_id = $1 AND revoked_at IS NULL`, id)
		return err
	}) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *API) listServers(w http.ResponseWriter, r *http.Request, _ user) {
	type row struct {
		ID            int64      `json:"id"`
		Name          string     `json:"name"`
		AgentVersion  *string    `json:"agent_version"`
		LastHeartbeat *time.Time `json:"last_heartbeat_at"`
	}
	rows, _ := a.DB.Query(r.Context(), `SELECT s.id, s.name, g.version, s.last_heartbeat_at
		FROM servers s LEFT JOIN server_agents g ON g.server_id = s.id ORDER BY s.name`)
	servers, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		internal(w, err)
		return
	}
	reply(w, http.StatusOK, servers)
}

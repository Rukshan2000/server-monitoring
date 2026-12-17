package api

import (
	"context"
	"errors"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	errNotFound  = errors.New("not found")
	errForbidden = errors.New("only a superadmin can do that")
)

// userError maps constraint violations to client errors.
func userError(w http.ResponseWriter, err error) {
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, errNotFound):
		fail(w, http.StatusNotFound, "not found")
	case errors.Is(err, errForbidden):
		fail(w, http.StatusForbidden, err.Error())
	case errors.As(err, &pg) && pg.Code == "23505":
		fail(w, http.StatusConflict, "a user with that email already exists")
	case errors.As(err, &pg) && pg.Code == "23503":
		fail(w, http.StatusBadRequest, "unknown role")
	default:
		internal(w, err)
	}
}

// isSuper is true for users who hold apikeys.manage (the superadmin role).
func isSuper(u user) bool { return slices.Contains(u.Permissions, "apikeys.manage") }

func (a *API) listUsers(w http.ResponseWriter, r *http.Request, actor user) {
	type row struct {
		ID       int64  `json:"id"`
		Email    string `json:"email"`
		Role     string `json:"role"`
		Disabled bool   `json:"disabled"`
	}
	rows, _ := a.DB.Query(r.Context(), `SELECT id, email, role, disabled FROM users WHERE $1 OR NOT hidden ORDER BY id`, isSuper(actor))
	users, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		internal(w, err)
		return
	}
	reply(w, http.StatusOK, users)
}

func (a *API) createUser(w http.ResponseWriter, r *http.Request, actor user) {
	var in struct{ Email, Password, Role string }
	if !decode(w, r, &in) {
		return
	}
	if in.Role == "superadmin" && !isSuper(actor) {
		fail(w, http.StatusForbidden, "only a superadmin can create a superadmin")
		return
	}
	if addr, err := mail.ParseAddress(in.Email); err != nil || addr.Address != in.Email {
		fail(w, http.StatusBadRequest, "invalid email")
		return
	}
	if !validPassword(in.Password) {
		fail(w, http.StatusBadRequest, "password must be 12 to 256 characters")
		return
	}
	var id int64
	err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `INSERT INTO users (email, password_hash, role) VALUES ($1, $2, $3) RETURNING id`,
			in.Email, HashPassword(in.Password), in.Role).Scan(&id); err != nil {
			return err
		}
		return a.audit(r.Context(), tx, r, actor.ID, "user.create", in.Email+" role="+in.Role)
	})
	if err != nil {
		userError(w, err)
		return
	}
	reply(w, http.StatusCreated, map[string]int64{"id": id})
}

// updateUser changes another user's role, disabled flag or password and signs them out.
// Admins cannot edit themselves here, so the acting admin always remains an admin.
func (a *API) updateUser(w http.ResponseWriter, r *http.Request, actor user) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	if id == actor.ID {
		fail(w, http.StatusBadRequest, "you cannot change your own account here")
		return
	}
	var in struct {
		Role     *string
		Disabled *bool
		Password *string
	}
	if !decode(w, r, &in) {
		return
	}
	var hash *string
	if in.Password != nil {
		if !validPassword(*in.Password) {
			fail(w, http.StatusBadRequest, "password must be 12 to 256 characters")
			return
		}
		h := HashPassword(*in.Password)
		hash = &h
	}
	err = pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
		// Serialize role changes so two admins cannot demote each other at once.
		if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(727002)`); err != nil {
			return err
		}
		var stillAdmin bool
		if err := tx.QueryRow(r.Context(), `SELECT role IN ('admin', 'superadmin') AND NOT disabled FROM users WHERE id = $1`, actor.ID).Scan(&stillAdmin); err != nil {
			return err
		}
		if !stillAdmin {
			return errNotFound
		}
		// Hidden accounts do not exist for admins, and only a superadmin can touch or grant a superadmin.
		var targetRole string
		var hidden bool
		if err := tx.QueryRow(r.Context(), `SELECT role, hidden FROM users WHERE id = $1`, id).Scan(&targetRole, &hidden); errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		} else if err != nil {
			return err
		}
		if hidden && !isSuper(actor) {
			return errNotFound
		}
		if (targetRole == "superadmin" || (in.Role != nil && *in.Role == "superadmin")) && !isSuper(actor) {
			return errForbidden
		}
		var target string
		err := tx.QueryRow(r.Context(), `UPDATE users SET role = COALESCE($2, role), disabled = COALESCE($3, disabled),
			password_hash = COALESCE($4, password_hash) WHERE id = $1
			RETURNING email || ' role=' || role || ' disabled=' || disabled`, id, in.Role, in.Disabled, hash).Scan(&target)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		} else if err != nil {
			return err
		}
		if hash != nil {
			target += " password=reset"
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
		return a.audit(r.Context(), tx, r, actor.ID, "user.update", target)
	})
	if err != nil {
		userError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) changePassword(w http.ResponseWriter, r *http.Request, u user) {
	if !a.logins.allow(a.clientIP(r), 10, time.Minute) {
		fail(w, http.StatusTooManyRequests, "too many attempts, try again in a minute")
		return
	}
	var in struct{ Current, New string }
	if !decode(w, r, &in) {
		return
	}
	var hash string
	if err := a.DB.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&hash); err != nil {
		internal(w, err)
		return
	}
	if len(in.Current) > maxPassword || !checkPassword(hash, in.Current) {
		fail(w, http.StatusForbidden, "current password is wrong")
		return
	}
	if !validPassword(in.New) {
		fail(w, http.StatusBadRequest, "password must be 12 to 256 characters")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, u.ID, HashPassword(in.New)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		return a.audit(ctx, tx, r, u.ID, "password.change", "")
	})
	if err != nil {
		internal(w, err)
		return
	}
	http.SetCookie(w, a.sessionCookie("", -1))
	w.WriteHeader(http.StatusNoContent)
}

// listAudit returns the newest entries; ?before=<id> pages backwards.
func (a *API) listAudit(w http.ResponseWriter, r *http.Request, _ user) {
	type row struct {
		ID     int64     `json:"id"`
		At     time.Time `json:"at"`
		UserID *int64    `json:"user_id"`
		Action string    `json:"action"`
		Target string    `json:"target"`
		IP     string    `json:"ip"`
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	rows, _ := a.DB.Query(r.Context(), `SELECT id, at, user_id, action, target, ip FROM audit_logs
		WHERE $1 = 0 OR id < $1 ORDER BY id DESC LIMIT 100`, before)
	logs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		internal(w, err)
		return
	}
	reply(w, http.StatusOK, logs)
}

package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// queryJSON runs a SELECT and replies with its rows as a JSON array; column names become keys.
func (a *API) queryJSON(w http.ResponseWriter, r *http.Request, sql string, args ...any) {
	var out string
	if err := a.DB.QueryRow(r.Context(), `SELECT COALESCE(json_agg(t), '[]')::text FROM (`+sql+`) t`, args...).Scan(&out); err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(out))
}

// writeError maps database errors caused by client input to 4xx replies.
func writeError(w http.ResponseWriter, err error) {
	var pg *pgconn.PgError
	var num *strconv.NumError
	code := ""
	if errors.As(err, &pg) {
		code = pg.Code
	}
	switch {
	case errors.Is(err, errTooMany):
		fail(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, errNotFound), errors.As(err, &num):
		fail(w, http.StatusNotFound, "not found")
	case code == "23505":
		fail(w, http.StatusConflict, "that name is already in use")
	case code == "23503":
		fail(w, http.StatusBadRequest, "refers to something that does not exist")
	case code == "23514", code == "23502", len(code) == 5 && code[:2] == "22":
		fail(w, http.StatusBadRequest, "a value is missing or out of range")
	default:
		internal(w, err)
	}
}

// change runs do in a transaction with an audit entry, then replies with do's result.
func (a *API) change(w http.ResponseWriter, r *http.Request, u user, action string, do func(context.Context, pgx.Tx) (target string, result any, err error)) {
	var result any
	err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
		target, res, err := do(r.Context(), tx)
		if err != nil {
			return err
		}
		result = res
		return a.audit(r.Context(), tx, r, u.ID, action, target)
	})
	switch {
	case err != nil:
		writeError(w, err)
	case result == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		reply(w, http.StatusOK, result)
	}
}

func pathID(r *http.Request) (int64, error) { return strconv.ParseInt(r.PathValue("id"), 10, 64) }

// affected turns a statement that matched nothing into a 404.
func affected(tag pgconn.CommandTag, err error) error {
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}
	return err
}

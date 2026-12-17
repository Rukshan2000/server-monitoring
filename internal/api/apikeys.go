package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

const keyPrefix = "mk_"

func (a *API) listKeys(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT k.id, k.name, u.email AS user, u.role, k.created_at, k.last_used_at
		FROM api_keys k JOIN users u ON u.id = k.user_id ORDER BY k.id DESC`)
}

// createKey returns the key once; only its hash is kept.
func (a *API) createKey(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		UserID int64 `json:"user_id"`
		Name   string
	}
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 || in.UserID == 0 {
		fail(w, http.StatusBadRequest, "a name and a user are required")
		return
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	token := keyPrefix + hex.EncodeToString(raw)
	a.change(w, r, u, "apikey.create", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		_, err := tx.Exec(ctx, `INSERT INTO api_keys (user_id, name, token_hash) VALUES ($1, $2, $3)`, in.UserID, in.Name, hashToken(token))
		return in.Name, map[string]string{"token": token}, err
	})
}

// keyUser authenticates "Authorization: Bearer mk_...". ok is false when the header holds no key.
func (a *API) keyUser(ctx context.Context, header string) (u user, ok bool, err error) {
	token, found := strings.CutPrefix(header, "Bearer "+keyPrefix)
	if !found {
		return u, false, nil
	}
	err = a.DB.QueryRow(ctx, `
		WITH k AS (UPDATE api_keys SET last_used_at = now() WHERE token_hash = $1 RETURNING user_id)
		SELECT u.id, u.email, u.role, array(SELECT permission FROM role_permissions WHERE role = u.role ORDER BY 1)
		FROM k JOIN users u ON u.id = k.user_id WHERE NOT u.disabled`, hashToken(keyPrefix+token)).Scan(&u.ID, &u.Email, &u.Role, &u.Permissions)
	return u, true, err
}

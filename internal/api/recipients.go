package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

var nonDigit = regexp.MustCompile(`\D`)

func (a *API) listRecipients(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT id, name, number, enabled, critical, warning, recovery, logins FROM whatsapp_recipients ORDER BY name`)
}

func (a *API) saveRecipient(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Name, Number                                 string
		Enabled, Critical, Warning, Recovery, Logins bool
	}
	if !decode(w, r, &in) {
		return
	}
	in.Name, in.Number = strings.TrimSpace(in.Name), strings.TrimSpace(in.Number)
	if in.Name == "" || len(in.Name) > 100 || !phoneRE.MatchString(in.Number) {
		fail(w, http.StatusBadRequest, "a name and a number with country code (e.g. +94771234567) are required")
		return
	}
	a.change(w, r, u, "recipient.save", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		args := []any{in.Name, in.Number, in.Enabled, in.Critical, in.Warning, in.Recovery, in.Logins}
		if r.PathValue("id") == "" {
			_, err := tx.Exec(ctx, `INSERT INTO whatsapp_recipients (name, number, enabled, critical, warning, recovery, logins)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, args...)
			return in.Name + " " + in.Number, nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		return in.Name + " " + in.Number, nil, affected(tx.Exec(ctx, `UPDATE whatsapp_recipients SET name = $1, number = $2, enabled = $3,
			critical = $4, warning = $5, recovery = $6, logins = $7 WHERE id = $8`, append(args, id)...))
	})
}

// recipientNumbers lists who wants this kind of message: severity is critical, warning or info (an SSH login);
// kind is firing or recovery. A recovery goes to those who asked for recoveries, whatever its severity was.
func (a *API) recipientNumbers(ctx context.Context, severity, kind string) ([]string, error) {
	rows, err := a.DB.Query(ctx, `SELECT number FROM whatsapp_recipients WHERE enabled AND CASE
		WHEN $2 = 'recovery' THEN recovery WHEN $1 = 'info' THEN logins WHEN $1 = 'critical' THEN critical ELSE warning END`, severity, kind)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// withRecipients adds numbers to a channel's own list, once per phone number.
func withRecipients(have, add []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range append(append([]string{}, have...), add...) {
		if d := nonDigit.ReplaceAllString(n, ""); !seen[d] {
			seen[d] = true
			out = append(out, n)
		}
	}
	return out
}

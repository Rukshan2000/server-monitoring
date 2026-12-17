package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/argon2"
)

const (
	sessionTTL  = 12 * time.Hour
	minPassword = 12
	maxPassword = 256
)

func validPassword(p string) bool { return len(p) >= minPassword && len(p) <= maxPassword }

// HashPassword returns "salt$key" using argon2id (19 MiB, 2 passes).
func HashPassword(password string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	enc := base64.RawStdEncoding.EncodeToString
	return enc(salt) + "$" + enc(derive(password, salt))
}

func derive(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, 32)
}

func checkPassword(hash, password string) bool {
	s, k, _ := strings.Cut(hash, "$")
	salt, err1 := base64.RawStdEncoding.DecodeString(s)
	key, err2 := base64.RawStdEncoding.DecodeString(k)
	return err1 == nil && err2 == nil && subtle.ConstantTimeCompare(derive(password, salt), key) == 1
}

// dummyHash makes unknown emails cost the same time as wrong passwords.
var dummyHash = HashPassword("no such user")

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

type user struct {
	ID          int64    `json:"id"`
	Email       string   `json:"email"`
	Role        string   `json:"role"`
	Permissions []string `json:"permissions"`
}

type handler func(http.ResponseWriter, *http.Request, user)

// require authenticates the session cookie and, if permission is non-empty, authorizes it.
func (a *API) require(permission string, next handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, viaKey, err := a.keyUser(r.Context(), r.Header.Get("Authorization"))
		if !viaKey {
			var c *http.Cookie
			if c, err = r.Cookie("session"); err != nil {
				fail(w, http.StatusUnauthorized, "not signed in")
				return
			}
			err = a.DB.QueryRow(r.Context(), `
				SELECT u.id, u.email, u.role, array(SELECT permission FROM role_permissions WHERE role = u.role ORDER BY 1)
				FROM sessions s JOIN users u ON u.id = s.user_id
				WHERE s.token_hash = $1 AND s.expires_at > now() AND NOT u.disabled`,
				hashToken(c.Value)).Scan(&u.ID, &u.Email, &u.Role, &u.Permissions)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, http.StatusUnauthorized, "not signed in")
			return
		}
		if err != nil {
			internal(w, err)
			return
		}
		if permission != "" && !slices.Contains(u.Permissions, permission) {
			fail(w, http.StatusForbidden, "forbidden")
			return
		}
		next(w, r, u)
	})
}

func (a *API) sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: "session", Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: !strings.HasPrefix(a.PublicURL, "http://"), SameSite: http.SameSiteStrictMode}
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	if !a.logins.allow(a.clientIP(r), 10, time.Minute) {
		fail(w, http.StatusTooManyRequests, "too many attempts, try again in a minute")
		return
	}
	var in struct{ Email, Password string }
	if !decode(w, r, &in) {
		return
	}
	var id int64
	hash := dummyHash
	err := a.DB.QueryRow(r.Context(), `SELECT id, password_hash FROM users WHERE lower(email) = lower($1) AND NOT disabled`,
		in.Email).Scan(&id, &hash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		internal(w, err)
		return
	}
	if len(in.Password) > maxPassword || !checkPassword(hash, in.Password) || id == 0 {
		fail(w, http.StatusUnauthorized, "wrong email or password")
		return
	}
	token := rand.Text()
	err = pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE expires_at <= now()`); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO sessions VALUES ($1, $2, $3)`,
			hashToken(token), id, time.Now().Add(sessionTTL)); err != nil {
			return err
		}
		return a.audit(r.Context(), tx, r, id, "login", "")
	})
	if err != nil {
		internal(w, err)
		return
	}
	http.SetCookie(w, a.sessionCookie(token, int(sessionTTL.Seconds())))
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) logout(w http.ResponseWriter, r *http.Request, _ user) {
	c, _ := r.Cookie("session")
	if _, err := a.DB.Exec(context.WithoutCancel(r.Context()), `DELETE FROM sessions WHERE token_hash = $1`, hashToken(c.Value)); err != nil {
		internal(w, err)
		return
	}
	http.SetCookie(w, a.sessionCookie("", -1))
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) me(w http.ResponseWriter, _ *http.Request, u user) { reply(w, http.StatusOK, u) }

// limiter is a fixed-window counter per key.
// ponytail: in memory, so limits are per process; move to the database if the server is ever replicated.
type limiter struct {
	mu    sync.Mutex
	start time.Time
	hits  map[string]int
}

func (l *limiter) allow(key string, max int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.start) > window {
		l.start, l.hits = time.Now(), map[string]int{}
	}
	l.hits[key]++
	return l.hits[key] <= max
}

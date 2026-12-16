package api

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"monitor/internal/db"
)

const password = "correct horse battery"

// setup migrates a throwaway schema and drops it afterwards.
func setup(t *testing.T) (*API, http.Handler) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "test_" + strings.ToLower(rand.Text())
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		pool.Close()
	})
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second run must be a no-op
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{"admin", "operator", "viewer"} {
		if _, err := pool.Exec(ctx, `INSERT INTO users (email, password_hash, role) VALUES ($1, $2, $3)`,
			role+"@example.com", HashPassword(password), role); err != nil {
			t.Fatal(err)
		}
	}
	a := &API{DB: pool}
	return a, a.Handler()
}

func call(h http.Handler, method, path, body string, cookie *http.Cookie, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func want(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body)
	}
}

func login(t *testing.T, h http.Handler, email, pw string) *http.Cookie {
	t.Helper()
	w := call(h, "POST", "/api/login", `{"email":"`+email+`","password":"`+pw+`"}`, nil)
	want(t, w, 204)
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("weak session cookie: %+v", c)
	}
	return c
}

func TestPassword(t *testing.T) {
	h := HashPassword(password)
	if !checkPassword(h, password) || checkPassword(h, password+"x") || checkPassword("garbage", password) {
		t.Fatal("password verification is wrong")
	}
}

func TestAuthAndRBAC(t *testing.T) {
	_, h := setup(t)
	want(t, call(h, "GET", "/healthz", "", nil), 200)
	want(t, call(h, "GET", "/api/me", "", nil), 401)
	want(t, call(h, "GET", "/api/me", "", &http.Cookie{Name: "session", Value: "forged"}), 401)
	want(t, call(h, "POST", "/api/login", `{"email":"admin@example.com","password":"wrong"}`, nil), 401)
	want(t, call(h, "POST", "/api/login", `{"email":"ghost@example.com","password":"wrong"}`, nil), 401)

	admin := login(t, h, "ADMIN@example.com", password)
	for _, role := range []string{"operator", "viewer"} {
		c := login(t, h, role+"@example.com", password)
		want(t, call(h, "GET", "/api/me", "", c), 200)
		want(t, call(h, "GET", "/api/users", "", c), 403)
		want(t, call(h, "GET", "/api/audit", "", c), 403)
		want(t, call(h, "POST", "/api/users", `{}`, c), 403)
		want(t, call(h, "PATCH", "/api/users/1", `{"role":"admin"}`, c), 403)
	}
	want(t, call(h, "GET", "/api/users", "", admin), 200)
	want(t, call(h, "GET", "/api/audit", "", admin), 200)

	want(t, call(h, "POST", "/api/logout", "", admin), 204)
	want(t, call(h, "GET", "/api/me", "", admin), 401)
}

func TestUserManagement(t *testing.T) {
	a, h := setup(t)
	admin := login(t, h, "admin@example.com", password)
	body := `{"email":"new@example.com","password":"` + password + `","role":"viewer"}`
	want(t, call(h, "POST", "/api/users", body, admin), 201)
	want(t, call(h, "POST", "/api/users", body, admin), 409)
	want(t, call(h, "POST", "/api/users", `{"email":"x@example.com","password":"`+password+`","role":"root"}`, admin), 400)
	want(t, call(h, "POST", "/api/users", `{"email":"x@example.com","password":"short","role":"viewer"}`, admin), 400)
	want(t, call(h, "PATCH", "/api/users/1", `{"disabled":true}`, admin), 400) // self
	want(t, call(h, "PATCH", "/api/users/999", `{"disabled":true}`, admin), 404)

	viewer := login(t, h, "viewer@example.com", password)
	want(t, call(h, "PATCH", "/api/users/3", `{"disabled":true}`, admin), 204)
	want(t, call(h, "GET", "/api/me", "", viewer), 401)
	want(t, call(h, "POST", "/api/login", `{"email":"viewer@example.com","password":"`+password+`"}`, nil), 401)

	var n int
	if err := a.DB.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE action IN ('user.create', 'user.update')`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("audit rows = %d, err %v; want 2", n, err)
	}
}

func TestChangeOwnPassword(t *testing.T) {
	_, h := setup(t)
	c := login(t, h, "viewer@example.com", password)
	want(t, call(h, "POST", "/api/me/password", `{"current":"wrong","new":"another long password"}`, c), 403)
	want(t, call(h, "POST", "/api/me/password", `{"current":"`+password+`","new":"another long password"}`, c), 204)
	want(t, call(h, "GET", "/api/me", "", c), 401)
	login(t, h, "viewer@example.com", "another long password")
}

func TestCrossSiteAndRateLimit(t *testing.T) {
	_, h := setup(t)
	admin := login(t, h, "admin@example.com", password)
	want(t, call(h, "POST", "/api/logout", "", admin, "Sec-Fetch-Site", "cross-site"), 403)
	want(t, call(h, "GET", "/api/me", "", admin), 200)

	for i := range 10 {
		w := call(h, "POST", "/api/login", `{"email":"admin@example.com","password":"no"}`, nil)
		if i < 9 {
			want(t, w, 401)
		} else { // the successful login above used one attempt
			want(t, w, 429)
		}
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:5000"
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	for trust, ip := range map[bool]string{false: "10.0.0.1", true: "203.0.113.9"} {
		if got := (&API{TrustProxy: trust}).clientIP(r); got != ip {
			t.Fatal("trust=" + strconv.FormatBool(trust) + " got " + got)
		}
	}
}

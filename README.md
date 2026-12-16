# Server Monitoring Platform

Self-hosted monitoring for Linux servers. Design and phases: [PLAN.md](PLAN.md).

**Status:** Phase 2 of 12 (schema, authentication, roles, audit). No agent or dashboard yet.

## Run

Needs Go 1.27+ and PostgreSQL 16.

    createdb monitor
    DATABASE_URL=postgres:///monitor ADMIN_EMAIL=admin@example.com ADMIN_PASSWORD='choose-a-long-one' go run ./cmd/server

| Variable | Meaning | Default |
|---|---|---|
| `DATABASE_URL` | PostgreSQL connection string | required |
| `ADMIN_EMAIL`, `ADMIN_PASSWORD` | First admin; used only while there are no users | |
| `LISTEN_ADDR` | Listen address | `127.0.0.1:8080` |
| `TRUST_PROXY` | `true` behind a reverse proxy, so the real client IP is used | `false` |

The server speaks plain HTTP. Put a TLS reverse proxy in front of it anywhere but localhost.

## API

| Method and path | Permission |
|---|---|
| `GET /healthz` | none |
| `POST /api/login`, `POST /api/logout` | none, signed in |
| `GET /api/me`, `POST /api/me/password` | signed in |
| `GET, POST /api/users`, `PATCH /api/users/{id}` | `users.manage` |
| `GET /api/audit?before=<id>` | `audit.read` |

## Test

    createdb monitor_test
    TEST_DATABASE_URL=postgres:///monitor_test go test ./...

Without `TEST_DATABASE_URL` the database tests are skipped.

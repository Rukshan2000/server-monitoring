# Server Monitoring Platform

Self-hosted monitoring for Linux servers. Design and phases: [PLAN.md](PLAN.md).

**Status:** Phase 3 of 12. The server has authentication, roles and audit; the agent collects metrics but does not send them yet. No dashboard.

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

## Agent

Linux only. Runs as an unprivileged user.

    GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o agent ./cmd/agent   # or arm64
    ./agent -once            # system information and one sample
    ./agent -interval 10s    # one JSON sample per line until stopped

It reports CPU, memory, disks, network, TCP states and the top processes by CPU and memory
(names only, never command lines). Notes:

- Disks: one entry per device. Network filesystems that stop responding are skipped after 2 s.
- Network: loopback, `veth*` and interfaces that never carried traffic are omitted.
- CPU frequency and model are empty where the kernel does not report them (many VMs and ARM boards).
- Hosts that mount `/proc` with `hidepid` only show the agent its own processes.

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

Without `TEST_DATABASE_URL` the database tests are skipped. The live collector test only runs on Linux:

    GOOS=linux GOARCH=arm64 go test -c -o /tmp/agent.test ./internal/agent
    docker run --rm -v /tmp/agent.test:/t:ro debian:12 /t -test.v

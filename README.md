# Server Monitoring Platform

Self-hosted monitoring for Linux servers. Design and phases: [PLAN.md](PLAN.md).

**Status:** Phase 4 of 12. Agents enroll and send metrics, which are stored. No dashboard yet, and **old metrics are not deleted yet** (retention is Phase 5).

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
    ./agent once   # print system information and one sample; no server needed

### Connect an agent

1. Signed in as admin or operator, create a server: `POST /api/servers {"name":"web1"}`.
   The reply holds an `enrollment_token`, valid for one hour and usable once.
2. On the host, as the user that will run the agent:

       MONITOR_TOKEN=<token> ./agent enroll -server https://monitor.example.com
       ./agent run

`enroll` writes `/etc/monitor-agent/config.json` (mode 0600, holds the agent token) and `run` keeps
unsent samples in `/var/lib/monitor-agent/queue`. Both directories must be writable by that user;
change them with `-config` and `-queue-dir`. The systemd unit and installer come in Phase 12.

| `enroll` flag | Meaning | Default |
|---|---|---|
| `-interval` | Collection interval, 5s to 1h | `10s` |
| `-ca-file` | Extra trusted CA, for a private certificate | |
| `-insecure-http` | Allow plain HTTP to another host. Testing only | off |

`timeout` (15s) and `queue_max` (8640 samples, 24 h at 10 s) can be edited in the config file.

While the server is unreachable the agent queues samples and retries with growing delays, up to
5 minutes. A full queue drops the oldest. The server stores samples up to 48 hours old, so longer
outages lose data. Keep host clocks synchronised: samples over 5 minutes in the future are skipped.

To rotate a token, `POST /api/servers/{id}/enrollment` and run `enroll` again; the old token stops
working. To cut an agent off, `POST /api/servers/{id}/revoke`.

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
| `GET /api/servers` | `monitoring.read` |
| `POST /api/servers`, `POST /api/servers/{id}/enrollment`, `POST /api/servers/{id}/revoke` | `monitoring.write` |
| `POST /api/agent/enroll` | enrollment token |
| `POST /api/agent/metrics` | agent token |

## Test

    createdb monitor_test
    TEST_DATABASE_URL=postgres:///monitor_test go test ./...

Without `TEST_DATABASE_URL` the database tests are skipped. The live collector test only runs on Linux:

    GOOS=linux GOARCH=arm64 go test -c -o /tmp/agent.test ./internal/agent
    docker run --rm -v /tmp/agent.test:/t:ro debian:12 /t -test.v

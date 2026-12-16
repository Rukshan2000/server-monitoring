# Server Monitoring Platform: Architecture and Plan

Status: approved with the default decisions. All 12 phases built and tested (see Known limits for what has not been verified).

## 1. Repository analysis

The project directory is empty and is not a git repository. There is no framework, auth, database or convention to preserve. This is greenfield.

Local tools (macOS arm64): Node 22, PostgreSQL 16, Redis and Docker CLI are installed. The Docker daemon is not running. **Go is not installed.**

## 2. Architecture

```
Linux host                          Central platform
+------------------+   HTTPS/JSON   +------------------------------------+
| agent (Go)       |  gzip batches  | Caddy (TLS)                        |
|  collectors      +--------------->|   +- server (Go, one binary)       |
|  disk queue      |                |        REST API + static UI        |
|  systemd unit    |                |        ingest, rollups, retention  |
+------------------+                |        alerts, checks, notifiers   |
                                    |        SSE stream                  |
                   browser <--------+   +- PostgreSQL                    |
                                    +------------------------------------+
```

| Area | Choice | Reason |
|---|---|---|
| Agent | Go, static binary, `/proc`, `/sys`, `statfs`, `systemctl show` | Low overhead, no runtime to install |
| Backend | Go, stdlib `net/http`, `pgx` | One language; wire types shared with the agent |
| Database | PostgreSQL 16, native partitioning | Retention is dropping a partition; no extension needed |
| Live updates | SSE | Traffic is server to browser only; browser reconnects by itself |
| Frontend | React, TypeScript, Vite, Tailwind, uPlot | Static build embedded in the server binary; uPlot handles dense time series |
| Background work | Goroutines in the server process | No queue service needed at this size |
| Redis | Not used | One server instance has nothing to coordinate |

The agent only makes outbound connections. The server has no channel for sending commands to it.

Layout: `cmd/{server,agent}`, `internal/`, `migrations/`, `web/`, `deploy/`.

## 3. Data model

- **Identity:** users, roles, permissions, role_permissions, sessions, audit_logs
- **Inventory:** servers, server_agents, agent_tokens, enrollment_tokens, server_groups, tags, server_tags
- **Config:** metric_definitions, monitoring_configs, service_monitors, endpoint_monitors
- **Metrics:** host_samples, disk_samples, net_samples, endpoint_results, each with 1m and 1h rollup tables; latest process and service snapshots
- **Alerting:** alert_rules, alert_events, alert_notifications, notification_channels, maintenance_windows

Samples are **wide rows** (one row per host per interval, typed columns), not one row per metric. This cuts row count by roughly 30x. `metric_definitions` is the catalogue that alert rules and charts refer to.

Each batch is written with one insert statement per table. A unique key on (server, timestamp, device) makes agent retries harmless.

| Data | Default retention | Used for chart ranges |
|---|---|---|
| Raw (10 s) | 48 hours | 15 m, 1 h |
| 1 minute (avg, min, max) | 14 days | 6 h, 24 h, 7 d |
| 1 hour | 13 months | 30 d |
| Processes | latest snapshot only | process table |

Queries bucket results to about 500 points per series. At 300 agents, raw host samples are about 2.6 million rows a day, and several times that with disks and interfaces. Phase 11 load-tests this.

## 4. Security

- **Enrollment:** an admin creates a server and gets a single-use token that expires in 1 hour. The agent exchanges it for its own long-lived token. Only hashes are stored.
- **Rotation and revocation:** per agent, from the UI.
- **Install integrity:** release binaries are signed with an offline ed25519 key. The installer and updater verify the signature. `curl | sudo bash` still trusts your server for the script itself, so a download, inspect, then run path is documented too.
- **Agent privileges:** runs as its own unprivileged user under a hardened systemd unit. Updates are done by a separate root-owned timer that only installs signed releases.
- **Data minimisation:** process names only, no command lines or environment variables.
- **Users:** argon2id passwords, HttpOnly session cookies, CSRF protection, roles admin / operator / viewer enforced server-side, rate limits on login, enrollment and ingest.
- **Secrets:** SMTP, Telegram and Slack credentials encrypted with AES-GCM; key supplied by environment, not stored in the database.
- **Endpoint checks:** they make the server send requests to user-supplied addresses. Creation is limited to admin and operator; link-local and cloud metadata addresses are blocked, including after redirects and DNS resolution.

## 5. Phases

Each phase ends with a runnable app, passing tests and updated docs.

| # | Deliverable | Done when |
|---|---|---|
| 1 | Analysis and this plan | Approved |
| 2 | Schema, migrations, auth, RBAC, audit | Auth and authorization tests pass on real PostgreSQL |
| 3 | Agent collectors | Parser tests on `/proc` fixtures; runs in Linux containers |
| 4 | Enrollment, ingest, disk queue, backoff | Server stopped and restarted with no gap or duplicate |
| 5 | Rollups, retention, history API | Aggregation and partition-drop tests pass |
| 6 | Overview and server inventory | Search, filter, sort, page, groups, tags work |
| 7 | Server detail pages and charts | All ten sections show real agent data |
| 8 | SSE live updates, online/offline | Stopped agent shows offline without reload |
| 9 | Alert engine, Email, Telegram, Slack | Fire, dedupe, recover, ack, assign, silence, maintenance tested |
| 10 | Service and endpoint monitoring | Status, HTTP, TCP, TLS expiry, alerting tested |
| 11 | Hardening, integration and load tests | 300 simulated agents, results recorded |
| 12 | Compose deploy, installer, updater, docs | Clean install on a fresh Linux VM |

The 14 UI pages are spread over phases 6 to 10, with settings, users and audit UI in 6.

## 6. Decisions to confirm

1. **Backend language.** Proposed: Go (needs `brew install go`). Alternative: Node/TypeScript, if that is what you or your team will maintain.
2. **Monitored distros.** Proposed: systemd-based Ubuntu 22.04+, Debian 12+, RHEL family 9+, on amd64 and arm64.
3. **Scale target.** Proposed: a single central instance for up to about 300 agents. High availability is out of scope.
4. **Endpoint checks.** Proposed: run from the central server. Checking `localhost` ports from the agent can be added.
5. **Tenancy.** Proposed: one organisation, no multi-tenant separation. This is expensive to change later.

## 7. Known limits

- If the central server is down, nothing alerts you to that. Use a second, independent check.
- systemd behaviour cannot be verified on macOS or in a plain container. Phases 10 and 12 need a Linux VM.
- Email, Telegram and Slack are tested against local fakes until you provide real credentials.
- Verified only in containers on Docker Desktop. The installer was run on Debian 12 arm64; other distros, amd64 and physical hardware are untested.
- Real SMTP, Telegram and Slack delivery and a public (Let's Encrypt) certificate are untested.
- The dashboard has no automated tests.

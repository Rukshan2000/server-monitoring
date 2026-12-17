# Server Monitoring Platform

Self-hosted monitoring for Linux servers: our own agent, ingestion API, storage, alert engine,
notifications and dashboard. No third-party monitoring software. Design: [PLAN.md](PLAN.md).

## Deploy

**Quick install** (Ubuntu/Debian, root access). Installs Docker, builds and signs the agent, generates secrets and starts everything:

    curl -fsSL https://raw.githubusercontent.com/Rukshan2000/server-monitoring/main/deploy/setup.sh | sudo bash

It asks for the admin email and password (blank = generate). With no domain it serves plain HTTP on the server's IP;
for HTTPS add `DOMAIN=monitor.example.com` (DNS pointing at the server, ports 80/443 open) and optionally
`HTTP_PORT=8080` after `sudo`. Re-running updates in place and keeps `deploy/.env` and the signing key.

**Uninstall the dashboard server:**

    curl -fsSL https://raw.githubusercontent.com/Rukshan2000/server-monitoring/main/deploy/uninstall.sh | sudo bash

It asks whether to also delete the database, `.env` and signing keys (`PURGE=1` skips the question and deletes them). Agents on monitored hosts are removed separately, see below.

**Manual deploy**

On a host with Docker and a DNS name pointing at it (ports 80 and 443 open). Signing also needs
Go 1.27+, on this host or wherever you keep the key.

    mkdir -p ~/monitor-keys && go run ./cmd/release keygen ~/monitor-keys   # once; keep release.key offline
    deploy/release.sh 1.0.0 ~/monitor-keys/release.key
    cp deploy/.env.example deploy/.env    # then fill it in
    docker compose -f deploy/compose.yaml up -d --build

Caddy obtains the TLS certificate. Sign in at `https://<DOMAIN>` with the admin from `.env`,
then remove `ADMIN_PASSWORD` from the file.

**Back up** the database volume and `SECRET_KEY`.

## Add a server

Servers → Register server. Run the command shown on the host:

    curl -fsSL https://<DOMAIN>/install.sh | sudo MONITOR_TOKEN=<token> bash

Needs systemd, curl and OpenSSL 3, on amd64 or arm64. The script verifies the agent's signature,
creates an unprivileged `monitor-agent` user, enrolls, installs the service and a daily update timer,
and checks that data is arriving.

The script itself is trusted as served. To avoid that, download and read it first, and pass your own
copy of the public key: `sudo PUBKEY_FILE=release.pub MONITOR_TOKEN=<token> bash install.sh`.

**Manual install:** copy the agent binary to `/usr/local/bin/monitor-agent`, then as a dedicated user
that can write `/etc/monitor-agent` and `/var/lib/monitor-agent`:

    MONITOR_TOKEN=<token> monitor-agent enroll -server https://<DOMAIN>
    monitor-agent run

**Uninstall:** run `curl -fsSL https://<DOMAIN>/uninstall.sh | sudo bash` on the host, then delete
the server in the dashboard. It removes the service, update timer, binary, configuration, unsent data
and the `monitor-agent` user.

**Update agents:** run `deploy/release.sh` with a higher version. Agents pick it up within a day, or
at once with `sudo monitor-agent update`. Only releases signed with your key and newer than the
running one are installed.

**Rotate or cut off an agent:** Agents page.

## WhatsApp notifications

Alerts can be sent to WhatsApp numbers through [whatsapp-web.js](https://wwebjs.dev), which runs as the `whatsapp`
container next to the server. It drives WhatsApp Web with one *bot number* (the account the messages come from).

1. Channels page → the "WhatsApp bot number" card shows a QR code. On the bot phone open WhatsApp → Linked devices →
   Link a device and scan it. The link survives restarts (volume `wa`).
2. Channels → Add → Type **WhatsApp** (once; it is only the delivery route).
3. Channels → **WhatsApp recipients** → Add person: name, number with country code (e.g. `+94771234567`), and tick what
   that person gets: critical alerts, warnings, recoveries, SSH logins (off by default, it can be noisy). Edit a person
   any time to change their choices. **Send test** on the channel goes to every enabled person.

Add or remove numbers any time by editing the channel. This is an unofficial client: use a dedicated number, send only
to people who expect the messages, and expect that WhatsApp may block the number.

## Claude (MCP) for fixing server issues

`mcp/` is an [MCP](https://modelcontextprotocol.io) server that lets Claude see what is wrong and act on it through the
dashboard API. `.mcp.json` registers it for Claude Code in this repository.

    cd mcp && npm install
    export MONITOR_URL=http://<server>:<port> MONITOR_TOKEN=<API key from Users → API keys>

Then ask Claude "triage the servers" (or run the `triage` prompt). Tools: `diagnose` (start here: everything that is wrong,
with next steps), `list_servers`, `get_server`, `list_alerts`, `list_endpoints`, `endpoint_history`, `recent_events`,
`whatsapp_status`, and, with an operator account, `acknowledge_alert`, `set_endpoint_known_down`, `update_endpoint_target`,
`add_endpoint`. Use a **viewer** account if you want Claude read-only. To let it fix things on the hosts themselves it
needs SSH access in your own session; the MCP does not run commands on servers.

**Run it on the server** (so anyone with the token can connect, no local install): in the dashboard go to Users, add an
operator (or viewer) user for it, then **API keys → Create key** for that user and copy the key (shown once). In
`deploy/.env` set `COMPOSE_PROFILES=mcp`, `MCP_API_KEY=<that key>` and `MCP_TOKEN` (`openssl rand -hex 24`), then run
`docker compose -f deploy/compose.yaml up -d --build mcp caddy`. It is served at `<dashboard URL>/mcp`:

    claude mcp add --transport http server-monitoring http://<server>:<port>/mcp --header "Authorization: Bearer <MCP_TOKEN>"

Over plain HTTP the token is visible on the network; use a domain with HTTPS.


| Topic | Behaviour |
|---|---|
| Collection | Every 10 s by default; set globally in Settings or per server |
| Outages | The agent queues 24 h on disk and resends. The server accepts samples up to 48 h old |
| Retention | Raw 48 h, 1-minute summaries 14 days, 1-hour summaries 13 months (Settings) |
| Alerts | Evaluated per rule interval; one open alert per rule, server and series. Restarting the server restarts "for N seconds" timers |
| Notifications | Email, Telegram, Slack; retried up to 8 times with growing delays. Credentials are encrypted with `SECRET_KEY` |
| Endpoint checks | Run from the monitoring server. Link-local and cloud metadata addresses are always refused; loopback unless `ALLOW_LOOPBACK_CHECKS=true` |
| Roles | admin: everything. operator: servers, monitors, rules, maintenance. viewer: read only |

**Disk space** for 300 servers: raw samples measured at about 1 GB per day (one disk and one interface
each). Summaries are larger; expect very roughly 40 GB in total at default retention (an estimate, not
measured). More disks or interfaces raise all of these.

Limits: one server process (no high availability). "Unusual traffic" means a threshold you set, not
anomaly detection. If the monitoring server itself is down nothing alerts you, so watch it from elsewhere.

## Server configuration

| Variable | Meaning | Default |
|---|---|---|
| `DATABASE_URL` | PostgreSQL connection string | required |
| `ADMIN_EMAIL`, `ADMIN_PASSWORD` | First admin; used only while there are no users | |
| `LISTEN_ADDR` | Listen address | `127.0.0.1:8080` |
| `TRUST_PROXY` | Take client IPs from the reverse proxy | `false` |
| `SECRET_KEY` | 32 bytes, base64; needed for notification channels | |
| `PUBLIC_URL` | External URL, used by the installer | |
| `AGENT_DIR` | Signed agent release (`deploy/release/`) | |
| `ALLOW_LOOPBACK_CHECKS` | Let endpoint checks reach the server itself | `false` |

## Develop

Needs Go 1.27+, Node 22 and PostgreSQL 16.

    (cd web && npm ci && npm run build)     # the dashboard is embedded in the server binary
    createdb monitor
    DATABASE_URL=postgres:///monitor ADMIN_EMAIL=admin@example.com ADMIN_PASSWORD='choose-a-long-one' go run ./cmd/server

For live reload run `npm run dev` in `web/` (it proxies `/api` to port 8080).

The API is JSON under `/api`; routes and required permissions are listed in
[internal/api/api.go](internal/api/api.go).

## Test

    createdb monitor_test
    TEST_DATABASE_URL=postgres:///monitor_test go test ./...

Without `TEST_DATABASE_URL` the database tests are skipped. Add `LOADTEST=1 -run TestLoad -v ./internal/api` for the 300-server load test. Linux-only agent tests run in a container:

    GOOS=linux GOARCH=arm64 go test -c -o /tmp/agent.test ./internal/agent
    docker run --rm -v /tmp/agent.test:/t:ro debian:12 /t -test.v

## Health and security

The **Health & security** page (and each server's Security tab) shows firewall state, SSH root and
password login, failed SSH logins in 24 h, pending security updates (Ubuntu), reboot required, ports
listening beyond localhost, and databases found on their usual ports (up, latency, exposed). The agent
reports this at start and every 10 minutes, without root and without database credentials.
"Unknown" means it could not be read, not that it is fine.

- The installer adds the agent to `systemd-journal` to count failed logins. That group can read all
  system logs; the agent sends only the count. Remove `SupplementaryGroups=` from the unit to opt out.
- Agents installed before 1.1.0 update themselves, but need the install command run once more (no
  token needed) to get that group.
- Not covered: database internals (slow queries, replication), custom iptables rules, malware scanning,
  and alert rules for these checks.

## Server control

The **Control** page (and each server's Control tab) copies ready-made `ssh` commands to start, stop,
restart and inspect Docker containers and services, and for performance, security and maintenance.
The dashboard runs nothing itself. App names you add are kept in your browser only.

**SSH login notifications:** every accepted SSH login is sent to all enabled notification channels
(whatever their severity filter) and listed in the Alert center. Needs agent 1.2.0 in the
`systemd-journal` group, which the installer sets up.

## License

[MIT](LICENSE)

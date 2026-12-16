-- Identity and access ---------------------------------------------------------
CREATE TABLE roles (name text PRIMARY KEY);
CREATE TABLE permissions (name text PRIMARY KEY);
CREATE TABLE role_permissions (
    role       text NOT NULL REFERENCES roles ON DELETE CASCADE,
    permission text NOT NULL REFERENCES permissions ON DELETE CASCADE,
    PRIMARY KEY (role, permission)
);
CREATE TABLE users (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email         text NOT NULL,
    password_hash text NOT NULL,
    role          text NOT NULL REFERENCES roles,
    disabled      boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_key ON users (lower(email));
CREATE TABLE sessions (
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE TABLE audit_logs (
    id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at      timestamptz NOT NULL DEFAULT now(),
    user_id bigint REFERENCES users ON DELETE SET NULL,
    action  text NOT NULL,
    target  text NOT NULL DEFAULT '',
    ip      text NOT NULL DEFAULT ''
);
CREATE INDEX audit_logs_at_idx ON audit_logs (at DESC);

INSERT INTO roles VALUES ('admin'), ('operator'), ('viewer');
INSERT INTO permissions VALUES ('monitoring.read'), ('monitoring.write'), ('users.manage'), ('audit.read');
INSERT INTO role_permissions VALUES
    ('admin', 'monitoring.read'), ('admin', 'monitoring.write'), ('admin', 'users.manage'), ('admin', 'audit.read'),
    ('operator', 'monitoring.read'), ('operator', 'monitoring.write'),
    ('viewer', 'monitoring.read');

-- Inventory and agents --------------------------------------------------------
CREATE TABLE server_groups (
    id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE
);
CREATE TABLE servers (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name              text NOT NULL UNIQUE,
    group_id          bigint REFERENCES server_groups ON DELETE SET NULL,
    system_info       jsonb NOT NULL DEFAULT '{}',
    last_heartbeat_at timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE tags (
    id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE
);
CREATE TABLE server_tags (
    server_id bigint NOT NULL REFERENCES servers ON DELETE CASCADE,
    tag_id    bigint NOT NULL REFERENCES tags ON DELETE CASCADE,
    PRIMARY KEY (server_id, tag_id)
);
CREATE TABLE server_agents (
    server_id     bigint PRIMARY KEY REFERENCES servers ON DELETE CASCADE,
    agent_uid     uuid NOT NULL UNIQUE,
    version       text NOT NULL,
    registered_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_tokens (
    token_hash bytea PRIMARY KEY,
    server_id  bigint NOT NULL REFERENCES servers ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);
CREATE INDEX agent_tokens_server_idx ON agent_tokens (server_id);
CREATE TABLE enrollment_tokens (
    token_hash bytea PRIMARY KEY,
    server_id  bigint NOT NULL REFERENCES servers ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz
);

-- Monitoring configuration ----------------------------------------------------
CREATE TABLE metric_definitions (
    key  text PRIMARY KEY,
    unit text NOT NULL
);
INSERT INTO metric_definitions VALUES
    ('cpu.usage', 'percent'), ('cpu.iowait', 'percent'), ('load.1', 'load'),
    ('memory.usage', 'percent'), ('swap.usage', 'percent'),
    ('disk.usage', 'percent'), ('disk.inodes', 'percent'),
    ('net.rx', 'bytes_per_second'), ('net.tx', 'bytes_per_second'), ('net.errors', 'per_second'),
    ('server.heartbeat_age', 'seconds'), ('service.active', 'boolean'),
    ('endpoint.up', 'boolean'), ('endpoint.response_time', 'milliseconds'), ('endpoint.cert_days', 'days');

CREATE TABLE monitoring_configs (
    server_id        bigint PRIMARY KEY REFERENCES servers ON DELETE CASCADE,
    interval_seconds int NOT NULL DEFAULT 10 CHECK (interval_seconds BETWEEN 5 AND 3600)
);
CREATE TABLE service_monitors (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES servers ON DELETE CASCADE,
    unit      text NOT NULL CHECK (unit ~ '^[A-Za-z0-9_@.:][A-Za-z0-9_@.:-]{0,254}$'),
    UNIQUE (server_id, unit)
);
CREATE TABLE endpoint_monitors (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id        bigint REFERENCES servers ON DELETE CASCADE,
    name             text NOT NULL,
    kind             text NOT NULL CHECK (kind IN ('http', 'tcp')),
    target           text NOT NULL,
    interval_seconds int NOT NULL DEFAULT 60 CHECK (interval_seconds BETWEEN 10 AND 86400),
    timeout_ms       int NOT NULL DEFAULT 5000 CHECK (timeout_ms BETWEEN 100 AND 60000),
    enabled          boolean NOT NULL DEFAULT true
);

-- Metrics. Partitions are created and dropped by the server at runtime. -------
CREATE TABLE host_samples (
    server_id bigint NOT NULL,
    ts        timestamptz NOT NULL,
    cpu_usage real, cpu_user real, cpu_system real, cpu_idle real, cpu_iowait real, cpu_mhz real,
    load1 real, load5 real, load15 real,
    mem_total bigint, mem_used bigint, mem_available bigint, mem_free bigint, mem_cached bigint, mem_buffers bigint,
    swap_total bigint, swap_used bigint,
    uptime_seconds bigint, process_count int, tcp_states jsonb,
    PRIMARY KEY (server_id, ts)
) PARTITION BY RANGE (ts);
CREATE TABLE disk_samples (
    server_id bigint NOT NULL,
    ts        timestamptz NOT NULL,
    mount     text NOT NULL,
    device    text NOT NULL,
    fstype    text NOT NULL,
    total_bytes bigint, used_bytes bigint, free_bytes bigint, inodes_total bigint, inodes_used bigint,
    read_ops real, write_ops real, read_bytes real, write_bytes real, io_util real,
    PRIMARY KEY (server_id, ts, mount)
) PARTITION BY RANGE (ts);
CREATE TABLE net_samples (
    server_id bigint NOT NULL,
    ts        timestamptz NOT NULL,
    iface     text NOT NULL,
    rx_bytes real, tx_bytes real, rx_packets real, tx_packets real,
    rx_errors real, tx_errors real, rx_dropped real, tx_dropped real,
    PRIMARY KEY (server_id, ts, iface)
) PARTITION BY RANGE (ts);
CREATE TABLE endpoint_results (
    monitor_id  bigint NOT NULL,
    ts          timestamptz NOT NULL,
    up          boolean NOT NULL,
    response_ms real,
    status_code int,
    cert_expires_at timestamptz,
    error       text,
    PRIMARY KEY (monitor_id, ts)
) PARTITION BY RANGE (ts);

-- Rollups share one long format: series is '' for host metrics, else mount or interface.
CREATE TABLE metric_rollups_1m (
    server_id bigint NOT NULL,
    metric    text NOT NULL,
    series    text NOT NULL DEFAULT '',
    ts        timestamptz NOT NULL,
    avg real NOT NULL, min real NOT NULL, max real NOT NULL, samples int NOT NULL,
    PRIMARY KEY (server_id, metric, series, ts)
) PARTITION BY RANGE (ts);
CREATE TABLE metric_rollups_1h (LIKE metric_rollups_1m INCLUDING ALL) PARTITION BY RANGE (ts);
CREATE TABLE endpoint_rollups_1h (
    monitor_id bigint NOT NULL,
    ts         timestamptz NOT NULL,
    checks     int NOT NULL,
    up_checks  int NOT NULL,
    avg_response_ms real, max_response_ms real,
    PRIMARY KEY (monitor_id, ts)
) PARTITION BY RANGE (ts);

-- Latest snapshots only, so these cannot grow with time.
CREATE TABLE process_snapshots (
    server_id bigint PRIMARY KEY REFERENCES servers ON DELETE CASCADE,
    ts        timestamptz NOT NULL,
    processes jsonb NOT NULL
);
CREATE TABLE service_status (
    monitor_id    bigint PRIMARY KEY REFERENCES service_monitors ON DELETE CASCADE,
    ts            timestamptz NOT NULL,
    active_state  text NOT NULL,
    sub_state     text NOT NULL,
    restart_count int,
    state_changed_at timestamptz
);

-- Alerting --------------------------------------------------------------------
CREATE TABLE notification_channels (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name             text NOT NULL UNIQUE,
    kind             text NOT NULL CHECK (kind IN ('email', 'telegram', 'slack')),
    config_encrypted bytea NOT NULL,
    enabled          boolean NOT NULL DEFAULT true
);
CREATE TABLE alert_rules (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name             text NOT NULL,
    metric           text NOT NULL REFERENCES metric_definitions,
    server_id        bigint REFERENCES servers ON DELETE CASCADE,
    group_id         bigint REFERENCES server_groups ON DELETE CASCADE,
    comparator       text NOT NULL CHECK (comparator IN ('>', '>=', '<', '<=', '=')),
    threshold        double precision NOT NULL,
    for_seconds      int NOT NULL DEFAULT 0 CHECK (for_seconds >= 0),
    interval_seconds int NOT NULL DEFAULT 30 CHECK (interval_seconds >= 10),
    severity         text NOT NULL CHECK (severity IN ('warning', 'critical')),
    enabled          boolean NOT NULL DEFAULT true,
    CHECK (server_id IS NULL OR group_id IS NULL)
);
CREATE TABLE alert_events (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    rule_id         bigint REFERENCES alert_rules ON DELETE SET NULL,
    server_id       bigint REFERENCES servers ON DELETE CASCADE,
    series          text NOT NULL DEFAULT '',
    severity        text NOT NULL,
    summary         text NOT NULL,
    value           double precision,
    started_at      timestamptz NOT NULL DEFAULT now(),
    resolved_at     timestamptz,
    acknowledged_at timestamptz,
    acknowledged_by bigint REFERENCES users ON DELETE SET NULL,
    assigned_to     bigint REFERENCES users ON DELETE SET NULL,
    suppressed      boolean NOT NULL DEFAULT false
);
-- Deduplication: at most one open alert per rule, server and series.
CREATE UNIQUE INDEX alert_events_open_key ON alert_events (rule_id, server_id, series) NULLS NOT DISTINCT
    WHERE resolved_at IS NULL AND rule_id IS NOT NULL;
CREATE INDEX alert_events_started_idx ON alert_events (started_at DESC);
CREATE TABLE alert_notifications (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id   bigint NOT NULL REFERENCES alert_events ON DELETE CASCADE,
    channel_id bigint NOT NULL REFERENCES notification_channels ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('firing', 'recovery')),
    attempts   int NOT NULL DEFAULT 0,
    sent_at    timestamptz,
    last_error text,
    UNIQUE (event_id, channel_id, kind)
);
CREATE TABLE maintenance_windows (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name      text NOT NULL,
    server_id bigint REFERENCES servers ON DELETE CASCADE,
    group_id  bigint REFERENCES server_groups ON DELETE CASCADE,
    starts_at timestamptz NOT NULL,
    ends_at   timestamptz NOT NULL CHECK (ends_at > starts_at)
);

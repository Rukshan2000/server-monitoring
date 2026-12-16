CREATE TABLE settings (
    id               boolean PRIMARY KEY DEFAULT true CHECK (id),
    default_interval int NOT NULL DEFAULT 10 CHECK (default_interval BETWEEN 5 AND 3600),
    offline_after    int NOT NULL DEFAULT 120 CHECK (offline_after BETWEEN 30 AND 86400),
    raw_hours        int NOT NULL DEFAULT 48 CHECK (raw_hours BETWEEN 48 AND 720),
    rollup_1m_days   int NOT NULL DEFAULT 14 CHECK (rollup_1m_days BETWEEN 7 AND 90),
    rollup_1h_days   int NOT NULL DEFAULT 395 CHECK (rollup_1h_days BETWEEN 30 AND 1830)
);
INSERT INTO settings DEFAULT VALUES;

INSERT INTO permissions VALUES ('settings.manage');
INSERT INTO role_permissions VALUES ('admin', 'settings.manage');

ALTER TABLE servers ADD COLUMN latest jsonb;
ALTER TABLE notification_channels ADD COLUMN min_severity text NOT NULL DEFAULT 'warning' CHECK (min_severity IN ('warning', 'critical'));
ALTER TABLE alert_notifications ADD COLUMN next_attempt_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE endpoint_monitors ADD CONSTRAINT endpoint_monitors_name_key UNIQUE (name);
CREATE INDEX alert_events_open_server ON alert_events (server_id) WHERE resolved_at IS NULL;

-- Oldest sample per server not yet rolled up.
CREATE TABLE rollup_dirty (server_id bigint PRIMARY KEY, since timestamptz NOT NULL);

INSERT INTO metric_definitions VALUES
    ('cpu.user', 'percent'), ('cpu.system', 'percent'), ('load.5', 'load'), ('load.15', 'load'),
    ('memory.used', 'bytes'), ('disk.read_bytes', 'bytes_per_second'), ('disk.write_bytes', 'bytes_per_second'),
    ('disk.read_ops', 'per_second'), ('disk.write_ops', 'per_second'), ('disk.io_util', 'percent'),
    ('net.rx_packets', 'per_second'), ('net.tx_packets', 'per_second'), ('net.dropped', 'per_second'),
    ('tcp.established', 'count'), ('process.count', 'count');

-- Every raw sample as (metric, series, value): shared by rollups, charts and alerts.
CREATE VIEW metric_points AS
SELECT h.server_id, h.ts, v.metric, ''::text AS series, v.value::real AS value
FROM host_samples h, LATERAL (VALUES
    ('cpu.usage', h.cpu_usage), ('cpu.user', h.cpu_user), ('cpu.system', h.cpu_system), ('cpu.iowait', h.cpu_iowait),
    ('load.1', h.load1), ('load.5', h.load5), ('load.15', h.load15),
    ('memory.used', h.mem_used::real), ('memory.usage', (100.0 * h.mem_used / NULLIF(h.mem_total, 0))::real),
    ('swap.usage', COALESCE(100.0 * h.swap_used / NULLIF(h.swap_total, 0), 0)::real),
    ('tcp.established', COALESCE((h.tcp_states->>'established')::real, 0)), ('process.count', h.process_count::real)
) v(metric, value)
UNION ALL
SELECT d.server_id, d.ts, v.metric, d.mount, v.value::real
FROM disk_samples d, LATERAL (VALUES
    ('disk.usage', (100.0 * d.used_bytes / NULLIF(d.used_bytes + d.free_bytes, 0))::real),
    ('disk.inodes', (100.0 * d.inodes_used / NULLIF(d.inodes_total, 0))::real),
    ('disk.read_bytes', d.read_bytes), ('disk.write_bytes', d.write_bytes),
    ('disk.read_ops', d.read_ops), ('disk.write_ops', d.write_ops), ('disk.io_util', d.io_util)
) v(metric, value)
UNION ALL
SELECT n.server_id, n.ts, v.metric, n.iface, v.value::real
FROM net_samples n, LATERAL (VALUES
    ('net.rx', n.rx_bytes), ('net.tx', n.tx_bytes), ('net.rx_packets', n.rx_packets), ('net.tx_packets', n.tx_packets),
    ('net.errors', n.rx_errors + n.tx_errors), ('net.dropped', n.rx_dropped + n.tx_dropped)
) v(metric, value);

CREATE VIEW server_overview AS
SELECT s.id, s.name, s.group_id, g.name AS group_name,
    ARRAY(SELECT t.name FROM server_tags st JOIN tags t ON t.id = st.tag_id WHERE st.server_id = s.id ORDER BY 1) AS tags,
    s.system_info->>'os' AS os, COALESCE(s.system_info->'ips'->>0, '') AS ip,
    a.version AS agent_version, a.registered_at, s.last_heartbeat_at,
    (SELECT interval_seconds FROM monitoring_configs WHERE server_id = s.id) AS interval_seconds,
    (s.latest->'cpu'->>'usage')::float8 AS cpu,
    100 * (s.latest->'memory'->>'used')::float8 / NULLIF((s.latest->'memory'->>'total')::float8, 0) AS memory,
    (SELECT max(100 * (d->>'used_bytes')::float8 / NULLIF((d->>'used_bytes')::float8 + (d->>'free_bytes')::float8, 0))
        FROM jsonb_array_elements(s.latest->'disks') d) AS disk,
    (SELECT sum((d->>'total_bytes')::float8) FROM jsonb_array_elements(s.latest->'disks') d) AS storage_bytes,
    (SELECT sum((n->>'rx_bytes')::float8) FROM jsonb_array_elements(s.latest->'net') n) AS rx,
    (SELECT sum((n->>'tx_bytes')::float8) FROM jsonb_array_elements(s.latest->'net') n) AS tx,
    (s.latest->>'uptime_seconds')::bigint AS uptime,
    CASE
        WHEN s.last_heartbeat_at IS NULL THEN 'pending'
        WHEN s.last_heartbeat_at < now() - make_interval(secs => (SELECT offline_after FROM settings)) THEN 'offline'
        WHEN EXISTS (SELECT 1 FROM alert_events e WHERE e.server_id = s.id AND e.resolved_at IS NULL AND NOT e.suppressed AND e.severity = 'critical') THEN 'critical'
        WHEN EXISTS (SELECT 1 FROM alert_events e WHERE e.server_id = s.id AND e.resolved_at IS NULL AND NOT e.suppressed) THEN 'warning'
        ELSE 'online'
    END AS status
FROM servers s
LEFT JOIN server_groups g ON g.id = s.group_id
LEFT JOIN server_agents a ON a.server_id = s.id;

INSERT INTO alert_rules (name, metric, comparator, threshold, for_seconds, severity) VALUES
    ('High CPU', 'cpu.usage', '>', 80, 300, 'warning'),
    ('High memory', 'memory.usage', '>', 90, 60, 'warning'),
    ('Disk filling up', 'disk.usage', '>', 85, 0, 'warning'),
    ('Disk almost full', 'disk.usage', '>', 95, 0, 'critical'),
    ('Server offline', 'server.heartbeat_age', '>', 120, 0, 'critical'),
    ('Service down', 'service.active', '<', 1, 0, 'critical'),
    ('Endpoint down', 'endpoint.up', '<', 1, 60, 'critical'),
    ('Certificate expiring', 'endpoint.cert_days', '<', 14, 0, 'warning');

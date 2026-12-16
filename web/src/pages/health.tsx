import { bytes, pct, Row, useData, when } from '../lib'
import { Page, Status } from '../ui'

type Level = 'ok' | 'warn' | 'bad' | 'unknown'
type Check = [label: string, level: Level, value: string]

const marks: Record<Level, [string, string]> = {
  ok: ['✓ OK', 'var(--good)'], warn: ['! Warning', 'var(--warn)'], bad: ['✕ Risk', 'var(--crit)'], unknown: ['? Unknown', 'var(--muted)'],
}

function checks(h: Row): Check[] {
  const n = (v: number | null | undefined, warn: number, bad: number): Level => v == null ? 'unknown' : v >= bad ? 'bad' : v >= warn ? 'warn' : 'ok'
  const out: Check[] = [
    ['Firewall', !h.firewall ? 'unknown' : h.firewall_active ? 'ok' : 'bad', !h.firewall ? 'none detected (custom rules are not visible)' : `${h.firewall} ${h.firewall_active ? 'active' : 'disabled'}`],
    ['SSH root login', !h.ssh_root_login ? 'unknown' : h.ssh_root_login === 'yes' ? 'bad' : 'ok', h.ssh_root_login || 'not readable'],
    ['SSH password login', !h.ssh_password_auth ? 'unknown' : h.ssh_password_auth === 'yes' ? 'warn' : 'ok', h.ssh_password_auth || 'not readable'],
    ['Failed SSH logins (24h)', n(h.failed_logins_24h, 20, 500), h.failed_logins_24h == null ? 'journal not readable' : String(h.failed_logins_24h)],
    ['Security updates', n(h.security_updates, 1, 20), h.security_updates == null ? 'not reported by this system' : `${h.security_updates} of ${h.updates} pending`],
    ['Reboot', h.reboot_required ? 'warn' : 'ok', h.reboot_required ? 'required' : 'not required'],
  ]
  for (const d of h.databases ?? []) {
    out.push([`${d.engine} :${d.port}`, !d.up ? 'bad' : d.public ? 'warn' : 'ok',
      !d.up ? 'not accepting connections' : `up, ${d.latency_ms.toFixed(1)} ms${d.public ? ', listening beyond localhost' : ''}`])
  }
  return out
}

function Mark({ level }: { level: Level }) {
  return <span className="whitespace-nowrap font-semibold" style={{ color: marks[level][1] }}>{marks[level][0]}</span>
}

export function HealthPanel({ health }: { health?: Row | null }) {
  if (!health) return <p className="muted">No report yet. The agent sends one at start and every 10 minutes; agents older than 1.1.0 do not send it.</p>
  return (
    <>
      <ul className="grid gap-x-6 gap-y-1 md:grid-cols-2">
        {checks(health).map(([label, level, value]) => (
          <li key={label} className="flex gap-3"><span className="w-24 flex-none"><Mark level={level} /></span><span className="w-44 flex-none">{label}</span><span className="muted min-w-0 break-words">{value}</span></li>
        ))}
      </ul>
      <p className="muted mt-2 break-words text-xs">Ports listening beyond localhost: {health.public_ports?.join(', ') || 'none'}. A firewall may still block them. Checked {when(health.checked_at)}.</p>
    </>
  )
}

export function Health() {
  const { data: rows, error } = useData<Row[]>('/health')
  if (error) return <p role="alert">{error}</p>
  const data = rows?.[0]
  if (!data) return <p className="muted">Loading…</p>
  return (
    <Page title="Health and security">
      <section className="panel p-3">
        <h2 className="mb-1 font-semibold">Monitoring database</h2>
        <p>{bytes(data.db_bytes)} · {data.db_connections} of {data.db_max_connections} connections · cache hit {pct(data.db_cache_hit)}</p>
      </section>
      {data.servers.map((s: Row) => {
        const found = s.health ? checks(s.health) : []
        const count = (l: Level) => found.filter((c) => c[1] === l).length
        return (
          <section key={s.id} className="panel p-3">
            <div className="mb-2 flex flex-wrap items-center gap-3">
              <h2 className="font-semibold"><a href={`#/servers/${s.id}`}>{s.name}</a></h2>
              <Status value={s.status} />
              <span className="muted">CPU {pct(s.cpu)} · Memory {pct(s.memory)} · Disk {pct(s.disk)}</span>
              {s.health && <span className="ml-auto">{count('bad')} risks, {count('warn')} warnings</span>}
            </div>
            <HealthPanel health={s.health} />
          </section>
        )
      })}
    </Page>
  )
}

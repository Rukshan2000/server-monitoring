import { useState } from 'react'
import { History, RangePicker } from '../charts'
import { api, Row, useData, when } from '../lib'
import { Field, Modal, Page, Status, Table, useEditor } from '../ui'
import { Bars, Donut } from '../visuals'

const serverOptions = (rows?: Row[]): [number, string][] => rows?.map((s) => [s.id, s.name]) ?? []

export function Services({ server, canWrite }: { server?: number; canWrite: boolean }) {
  const list = useData<Row[]>(`/services${server ? `?server=${server}` : ''}`)
  const servers = useData<{ items: Row[] }>('/servers?size=500', false)
  const fields: Field[] = [
    { name: 'server_id', label: 'Server', options: serverOptions(servers.data?.items) },
    { name: 'unit', label: 'systemd unit', help: 'For example nginx, apache2, mysql, postgresql, redis-server, docker or ssh.' },
  ]
  const editor = useEditor('/services', fields, list.reload, { server_id: server })
  const table = (
    <>
      <Table rows={list.data} error={list.error} empty="No services monitored." columns={[
        ['Server', (m) => <a href={`#/servers/${m.server_id}`}>{m.server}</a>],
        ['Unit', (m) => m.unit],
        ['State', (m) => <Status value={m.active_state ?? 'pending'} />],
        ['Detail', (m) => m.sub_state ?? '–'],
        ['Restarts', (m) => m.restart_count ?? '–'],
        ['Last change', (m) => when(m.state_changed_at)],
        ['Reported', (m) => when(m.ts)],
        ['', (m) => canWrite && editor.actions(m, false)],
      ]} />
      {editor.dialog}
    </>
  )
  return server
    ? <div className="space-y-2">{canWrite && editor.add}{table}</div>
    : <Page title="Service monitoring" actions={canWrite && editor.add}>{table}</Page>
}

const state = (e: Row) => e.known_down && !e.up ? 'known down' : !e.enabled || e.up == null ? 'pending' : e.up ? 'up' : 'down'
const rank: Record<string, number> = { down: 0, up: 1, pending: 2, 'known down': 3 }
const certDays = (e: Row) => e.cert_expires_at ? Math.floor((Date.parse(e.cert_expires_at) - Date.now()) / 86400000) : null
// Missing values sort last.
const sorts: Record<string, [string, (e: Row) => number]> = {
  down: ['Down first', (e) => rank[state(e)]],
  slow: ['Slowest first', (e) => -(e.response_ms ?? -1)],
  uptime: ['Lowest uptime first', (e) => e.uptime ?? 101],
  cert: ['Certificate expiring first', (e) => certDays(e) ?? 1e9],
  name: ['Name', () => 0],
}

/** One bar per recent check: height is response time, red is a failed check. */
function Checks({ recent }: { recent?: Row[] | null }) {
  if (!recent) return <div className="muted h-10 text-xs">waiting for the first check…</div>
  const top = Math.max(...recent.map((c) => c.ms ?? 0), 1)
  return (
    <svg viewBox="0 0 160 40" preserveAspectRatio="none" className="h-10 w-full" role="img"
      aria-label={`${recent.filter((c) => !c.up).length} of the last ${recent.length} checks failed`}>
      {recent.map((c, i) => {
        const h = c.up ? Math.max(3, (40 * (c.ms ?? 0)) / top) : 40
        return <rect key={i} x={(40 - recent.length + i) * 4} y={40 - h} width="3" height={h} fill={c.up ? 'var(--good)' : 'var(--crit)'} />
      })}
    </svg>
  )
}

export function Endpoints({ server, canWrite }: { server?: number; canWrite: boolean }) {
  const list = useData<Row[]>(`/endpoints${server ? `?server=${server}` : ''}`)
  const servers = useData<{ items: Row[] }>('/servers?size=500', false)
  const [shown, setShown] = useState<Row | null>(null)
  const [range, setRange] = useState('1h')
  const [search, setSearch] = useState('')
  const [only, setOnly] = useState('all')
  const [sort, setSort] = useState('down')
  const [view, setView] = useState('cards')
  const all = list.data ?? []
  const count = (s: string) => all.filter((e) => state(e) === s).length
  const q = search.trim().toLowerCase()
  const rows = all
    .filter((e) => (only === 'all' || state(e) === only) && `${e.name} ${e.target}`.toLowerCase().includes(q))
    .sort((a, b) => sorts[sort][1](a) - sorts[sort][1](b) || a.name.localeCompare(b.name))
  const mark = async (e: Row) => {
    try {
      await api(`/endpoints/${e.id}/known-down`, 'PUT', { known_down: !e.known_down })
      list.reload()
    } catch (err) {
      alert(String(err))
    }
  }
  const knownButton = (e: Row) => <button className="btn" onClick={() => mark(e)}
    title={e.known_down ? 'Raise alerts for this endpoint again' : 'Down on purpose: stop alerts and ignore it in the server status'}>
    {e.known_down ? 'Alert again' : 'Mark known down'}</button>
  const fields: Field[] = [
    { name: 'name', label: 'Name' },
    { name: 'kind', label: 'Type', options: [['http', 'HTTP / HTTPS'], ['tcp', 'TCP port']] },
    { name: 'target', label: 'Target', help: 'https://example.com/health or host:port. Checked from the monitoring server.' },
    { name: 'server_id', label: 'Related server', optional: true, options: serverOptions(servers.data?.items) },
    { name: 'interval_seconds', label: 'Check every (seconds)', type: 'number' },
    { name: 'timeout_ms', label: 'Timeout (ms)', type: 'number' },
    { name: 'enabled', label: 'Enabled', type: 'checkbox' },
  ]
  const editor = useEditor('/endpoints', fields, list.reload, { server_id: server, kind: 'http', interval_seconds: 60, timeout_ms: 5000, enabled: true })
  const table = (
    <>
      {!server && all.length > 0 && <div className="grid gap-3 lg:grid-cols-2">
        <Donut title="Availability now" center={`${count('up')}/${all.length}`} sub="up" slices={[
          { label: 'Up', value: count('up'), color: 'var(--good)' }, { label: 'Down', value: count('down'), color: 'var(--crit)' },
          { label: 'Known down', value: count('known down'), color: 'var(--muted)' },
          { label: 'Pending', value: count('pending'), color: 'var(--line)' }]} />
        <Bars title="Slowest responses" format={(v) => `${Math.round(v)} ms`}
          rows={all.filter((e) => e.up).sort((a, b) => b.response_ms - a.response_ms).slice(0, 6).map((e) => ({ label: e.name, value: e.response_ms }))} />
      </div>}
      <div className="flex flex-wrap items-center gap-2">
        {['all', 'down', 'known down', 'up', 'pending'].map((s) => <button key={s} aria-pressed={only === s} className={'btn' + (only === s ? ' btn-primary' : '')}
          onClick={() => setOnly(s)}>{s[0].toUpperCase() + s.slice(1)} ({s === 'all' ? all.length : count(s)})</button>)}
        <input type="search" aria-label="Search endpoints" placeholder="Search name or address" value={search} onChange={(e) => setSearch(e.target.value)} />
        <select aria-label="Sort endpoints" value={sort} onChange={(e) => setSort(e.target.value)}>
          {Object.entries(sorts).map(([k, [label]]) => <option key={k} value={k}>{label}</option>)}
        </select>
        <button className="btn ml-auto" onClick={() => setView(view === 'cards' ? 'table' : 'cards')}>{view === 'cards' ? 'Show table' : 'Show cards'}</button>
      </div>
      {list.error && <p role="alert">{list.error}</p>}
      {all.length > 0 && !rows.length && <p className="muted">No endpoints match.</p>}
      {view === 'cards' && rows.length > 0 ? <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {rows.map((e) => {
          const days = certDays(e)
          return (
            <li key={e.id} className="panel min-w-0 space-y-2 p-3" style={state(e) === 'down' ? { borderColor: 'var(--crit)' } : undefined}>
              <div className="flex items-center gap-2">
                <button className="mr-auto truncate font-semibold underline" title={e.target} onClick={() => setShown(e)}>{e.name}</button>
                <span className="whitespace-nowrap"><Status value={state(e)} /></span>
              </div>
              <Checks recent={e.recent} />
              <p className="muted text-xs">
                {e.response_ms == null ? '–' : `${Math.round(e.response_ms)} ms`} · HTTP {e.status_code ?? '–'} · {e.uptime == null ? '–' : `${Number(e.uptime).toFixed(1)}%`} up (24h)
                {days != null && <> · cert {days}d</>}
              </p>
              {state(e) === 'down' && e.error && <p className="truncate text-xs" title={e.error}>{e.error}</p>}
              {e.known_down && state(e) !== 'known down' && <p className="muted text-xs">Alerts are off for this endpoint.</p>}
              {canWrite && <div className="flex flex-wrap items-center gap-2">{(state(e) === 'down' || e.known_down) && knownButton(e)}{editor.actions(e)}</div>}
            </li>
          )
        })}
      </ul> : (view === 'table' || !all.length) && <Table rows={list.data && rows} empty="No endpoints monitored." columns={[
        ['Name', (e) => <button className="underline" onClick={() => setShown(e)}>{e.name}</button>],
        ['Target', (e) => e.target],
        ['State', (e) => <Status value={state(e)} />],
        ['HTTP status', (e) => e.status_code ?? '–'],
        ['Response time', (e) => e.response_ms == null ? '–' : `${Math.round(e.response_ms)} ms`],
        ['Certificate expires', (e) => e.cert_expires_at ? new Date(e.cert_expires_at).toLocaleDateString() : '–'],
        ['Error', (e) => <span title={e.error}>{e.error?.slice(0, 60) ?? ''}</span>],
        ['Checked', (e) => when(e.ts)],
        ['', (e) => canWrite && <div className="flex gap-2">{knownButton(e)}{editor.actions(e)}</div>],
      ]} />}
      {editor.dialog}
      {shown && (
        <Modal title={shown.name} onClose={() => setShown(null)}>
          <RangePicker value={range} onChange={setRange} />
          <div className="mt-3"><History path={`/endpoints/${shown.id}/history`} range={range} charts={[['Response time', ['endpoint.response_time'], 'ms']]} /></div>
        </Modal>
      )}
    </>
  )
  return server
    ? <div className="space-y-2">{canWrite && editor.add}{table}</div>
    : <Page title="Endpoint monitoring" actions={canWrite && editor.add}>{table}</Page>
}

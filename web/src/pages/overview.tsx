import { useState } from 'react'
import { Chart, RangePicker, Series } from '../charts'
import { bytes, pct, Row, useData, when } from '../lib'
import { Page, Status, Table } from '../ui'
import { BarGauges, Bars, Donut, Heatmap, level, LiveBadge, Rings, Spark, Tile, Timeline, Traffic } from '../visuals'

const stateColor: Record<string, string> = {
  online: 'var(--good)', warning: 'var(--warn)', critical: 'var(--crit)', offline: 'var(--crit)', pending: 'var(--muted)',
}

function ServerCard({ s, history }: { s: Row; history: Series[] }) {
  const trend = (metric: string) => history.find((h) => h.metric === metric && h.series === s.name)?.points.map((p) => p[1]) ?? []
  const stale = s.status === 'offline' || s.status === 'pending'
  return (
    <a href={`#/servers/${s.id}`} className="panel card block !text-(--ink) !no-underline p-3" style={{ '--state': stateColor[s.status] } as React.CSSProperties}>
      <div className="flex items-center gap-2">
        <strong className="mr-auto truncate">{s.name}</strong>
        <span className="text-xs"><Status value={s.status} /></span>
      </div>
      <div className="muted truncate text-xs">{s.ip || 'not installed'} {s.os && `· ${s.os}`}</div>
      <div className="mt-2 flex items-center gap-3" style={{ opacity: stale ? 0.35 : 1 }}>
        <Rings values={[['CPU', s.cpu, 'var(--s1)'], ['Memory', s.memory, 'var(--s3)'], ['Disk', s.disk, 'var(--s4)']]} />
        <dl className="flex-1 space-y-1 text-xs">
          {([['CPU', pct(s.cpu), 'var(--s1)'], ['Memory', pct(s.memory), 'var(--s3)'], ['Disk', pct(s.disk), 'var(--s4)']] as const).map(([k, v, c]) => (
            <div key={k} className="flex items-center gap-2"><span aria-hidden className="size-2 rounded-full" style={{ background: c }} /><dt className="mr-auto">{k}</dt><dd className="font-semibold">{v}</dd></div>
          ))}
          <div className="muted">↓ {bytes(s.rx, '/s')} ↑ {bytes(s.tx, '/s')}</div>
        </dl>
      </div>
      <div className="mt-2"><Spark points={trend('cpu.usage')} color="var(--s1)" label="CPU" /></div>
      <div><Spark points={trend('net.tx')} color="var(--s2)" label="traffic out" /></div>
    </a>
  )
}

export function Overview() {
  const [range, setRange] = useState('15m')
  const [group, setGroup] = useState('')
  const { data: o } = useData<Row>('/overview')
  const list = useData<{ items: Row[] }>(`/servers?size=500&sort=status${group ? `&group=${group}` : ''}`)
  const groups = useData<Row[]>('/groups', false)
  const fleet = useData<Series[]>(`/overview/history?range=${range}`)
  const each = useData<Series[]>(`/overview/history?range=${range}&by=server`)
  const alerts = useData<Row[]>('/alerts?state=open')

  const servers = list.data?.items ?? []
  const names = new Set(servers.map((s) => s.name))
  const history = (each.data ?? []).filter((s) => names.has(s.series))
  // The eight busiest lines; the heatmap below shows every server.
  const lines = (metric: string) => history.filter((s) => s.metric === metric)
    .sort((a, b) => Math.max(...b.points.map((p) => p[1])) - Math.max(...a.points.map((p) => p[1]))).slice(0, 8)
    .sort((a, b) => a.series.localeCompare(b.series))
  const total = (...metrics: string[]) => (fleet.data ?? []).filter((s) => metrics.includes(s.metric))
  const top = (key: string) => servers.filter((s) => s[key] != null && s.status !== 'offline').sort((a, b) => b[key] - a[key]).slice(0, 5)
    .map((s) => ({ label: s.name, value: s[key] as number, href: `#/servers/${s.id}` }))

  const series = (metric: string) => total(metric)[0]?.points.map((p) => p[1]) ?? []

  const usage = (title: string, v: number | null | undefined) => (
    <Donut title={title} center={v == null ? '–' : v.toFixed(0) + '%'} sub="average" format={(n) => n.toFixed(1) + '%'}
      slices={[{ label: 'Used', value: v ?? 0, color: level(v ?? 0) }, { label: 'Free', value: v == null ? 0 : 100 - v, color: 'var(--line)' }]} />
  )
  const used = servers.reduce((a, s) => a + ((s.storage_bytes ?? 0) * (s.disk ?? 0)) / 100, 0)

  return (
    <Page title="Fleet overview" actions={<>
      <LiveBadge stamp={list.data} />
      <select aria-label="Group" value={group} onChange={(e) => setGroup(e.target.value)}>
        <option value="">All groups</option>
        {groups.data?.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
      </select>
      <RangePicker value={range} onChange={setRange} />
      <button className="btn" onClick={() => (document.fullscreenElement ? document.exitFullscreen() : document.documentElement.requestFullscreen())}>Full screen</button>
    </>}>
      {o && (
        <div className="grid grid-cols-2 gap-2 md:grid-cols-4 xl:grid-cols-8">
          <Tile label="Servers" value={o.total} color="var(--s1)" />
          <Tile label="Online" value={o.online} color="var(--s6)" />
          <Tile label="Offline" value={o.offline} color={o.offline ? 'var(--s8)' : 'var(--s6)'} />
          <Tile label="Active alerts" value={o.alerts} color={o.critical ? 'var(--s8)' : o.alerts ? 'var(--s4)' : 'var(--s6)'} />
          <Tile label="Avg CPU" value={pct(o.cpu)} color="var(--s7)" points={series('cpu.usage')} />
          <Tile label="Avg memory" value={pct(o.memory)} color="var(--s3)" points={series('memory.usage')} />
          <Tile label="Network in" value={bytes(o.rx, '/s')} color="var(--s1)" points={series('net.rx')} />
          <Tile label="Network out" value={bytes(o.tx, '/s')} color="var(--s2)" points={series('net.tx')} />
        </div>
      )}
      {o && (
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <Donut title="Server health" center={o.total} sub="servers" slices={[
            { label: 'Healthy', value: o.online - o.warning - o.critical, color: 'var(--good)' }, { label: 'Warning', value: o.warning, color: 'var(--warn)' },
            { label: 'Critical', value: o.critical, color: 'var(--crit)' }, { label: 'Offline', value: o.offline, color: 'var(--s7)' },
            { label: 'Pending', value: o.pending, color: 'var(--muted)' },
          ]} />
          {usage('CPU', o.cpu)}
          {usage('Memory', o.memory)}
          <Donut title="Storage" center={o.storage_bytes ? Math.round((100 * used) / o.storage_bytes) + '%' : '–'} sub={bytes(o.storage_bytes)} format={(n) => bytes(n)}
            slices={[{ label: 'Used (approx.)', value: used, color: 'var(--s1)' }, { label: 'Free', value: Math.max(0, o.storage_bytes - used), color: 'var(--line)' }]} />
        </div>
      )}

      <div className="flex items-center gap-2"><h2 className="mr-auto font-semibold">Servers</h2><a href="#/servers">Add or manage</a></div>
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3 2xl:grid-cols-4">
        {servers.slice(0, 24).map((s) => <ServerCard key={s.id} s={s} history={history} />)}
      </div>
      {!servers.length && <p className="muted">No servers yet. Register one on the Servers page.</p>}
      {servers.length > 24 && <p className="muted">Showing the first 24 of {servers.length}. The rest are on the Servers page.</p>}

      <div className="grid gap-3 lg:grid-cols-3">
        <Bars title="Busiest CPU" rows={top('cpu')} format={pct} max={100} />
        <Bars title="Most memory used" rows={top('memory')} format={pct} max={100} />
        <Bars title="Most network out" rows={top('tx')} format={(v) => bytes(v, '/s')} />
      </div>
      <div className="grid gap-3 lg:grid-cols-2">
        <Traffic data={fleet.data ?? []} format={(v) => bytes(v, '/s')} />
        <BarGauges rows={servers.slice(0, 24).map((s) => ({ label: s.name, href: `#/servers/${s.id}`, values: [['CPU', s.cpu], ['Memory', s.memory], ['Disk', s.disk]] }))} />
      </div>
      <Timeline data={history} />
      <Heatmap title="CPU heatmap" data={history.filter((s) => s.metric === 'cpu.usage')} />
      <div className="grid gap-3 lg:grid-cols-2">
        <Chart key={'c' + range} title="CPU by server" unit="percent" data={lines('cpu.usage')} />
        <Chart key={'m' + range} title="Memory by server" unit="percent" data={lines('memory.usage')} />
        <Chart key={'r' + range} title="Received by server" unit="rate" data={lines('net.rx')} />
        <Chart key={'t' + range} title="Sent by server" unit="rate" data={lines('net.tx')} />
      </div>
      <h2 className="font-semibold">Active alerts {o?.alerts ? `(${o.alerts})` : ''}</h2>
      <Table rows={alerts.data?.slice(0, 10)} error={alerts.error} empty="No active alerts." columns={[
        ['Severity', (a) => <Status value={a.severity} />],
        ['Server', (a) => a.server_id ? <a href={`#/servers/${a.server_id}`}>{a.server}</a> : '–'],
        ['Alert', (a) => a.summary],
        ['Since', (a) => when(a.started_at)],
      ]} />
    </Page>
  )
}

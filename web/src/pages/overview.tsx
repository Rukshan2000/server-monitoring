import { useState } from 'react'
import { Gauge, History, RangePicker } from '../charts'
import { bytes, Row, useData, when } from '../lib'
import { Page, Status, Table } from '../ui'

export function Overview() {
  const [range, setRange] = useState('1h')
  const { data: o } = useData<Row>('/overview')
  const alerts = useData<Row[]>('/alerts?state=open')
  const tiles: [string, string | number, string?][] = o ? [
    ['Servers', o.total], ['Online', o.online], ['Offline', o.offline, o.offline ? 'var(--crit)' : undefined],
    ['Warning', o.warning, o.warning ? 'var(--warn)' : undefined], ['Critical', o.critical, o.critical ? 'var(--crit)' : undefined],
    ['Active alerts', o.alerts], ['Storage', bytes(o.storage_bytes)],
    ['Network in', bytes(o.rx, '/s')], ['Network out', bytes(o.tx, '/s')],
  ] : []
  return (
    <Page title="Overview" actions={<RangePicker value={range} onChange={setRange} />}>
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4 xl:grid-cols-6">
        {tiles.map(([label, value, color]) => (
          <div key={label} className="panel p-3">
            <div className="muted text-xs">{label}</div>
            <div className="text-2xl font-semibold" style={{ color }}>{value}</div>
          </div>
        ))}
      </div>
      <div className="grid grid-cols-2 gap-3">
        <Gauge label="Average CPU" value={o?.cpu} />
        <Gauge label="Average memory" value={o?.memory} />
      </div>
      <History path="/overview/history" range={range} charts={[
        ['Average CPU', ['cpu.usage'], 'percent'], ['Average memory', ['memory.usage'], 'percent'],
        ['Network traffic (all servers)', ['net.rx', 'net.tx'], 'rate'],
      ]} />
      <h2 className="font-semibold">Active alerts</h2>
      <Table rows={alerts.data?.slice(0, 10)} error={alerts.error} empty="No active alerts." columns={[
        ['Severity', (a) => <Status value={a.severity} />],
        ['Server', (a) => a.server_id ? <a href={`#/servers/${a.server_id}`}>{a.server}</a> : '–'],
        ['Alert', (a) => a.summary],
        ['Since', (a) => when(a.started_at)],
      ]} />
    </Page>
  )
}

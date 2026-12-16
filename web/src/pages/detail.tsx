import { useState } from 'react'
import { Gauge, History, RangePicker, Unit } from '../charts'
import { bytes, duration, pct, Row, useData, when } from '../lib'
import { Page, Status, Table } from '../ui'
import { Bars, Donut, level, LiveBadge } from '../visuals'
import { AlertTable } from './alerts'
import { HealthPanel } from './health'
import { ControlPanel } from './control'
import { Endpoints, Services } from './monitors'

const tabs = ['Overview', 'CPU', 'Memory', 'Storage', 'Network', 'Processes', 'Services', 'Endpoints', 'Alerts', 'Security', 'Control', 'System']

const charts: Record<string, [string, string[], Unit][]> = {
  Overview: [['CPU usage', ['cpu.usage'], 'percent'], ['Memory usage', ['memory.usage'], 'percent'], ['Disk usage', ['disk.usage'], 'percent'], ['Network traffic', ['net.rx', 'net.tx'], 'rate']],
  CPU: [['CPU usage', ['cpu.usage', 'cpu.user', 'cpu.system', 'cpu.iowait'], 'percent'], ['Load average', ['load.1', 'load.5', 'load.15'], 'number']],
  Memory: [['Memory usage', ['memory.usage'], 'percent'], ['Memory used', ['memory.used'], 'bytes'], ['Swap usage', ['swap.usage'], 'percent']],
  Storage: [['Disk usage', ['disk.usage'], 'percent'], ['Inode usage', ['disk.inodes'], 'percent'], ['Read throughput', ['disk.read_bytes'], 'rate'],
    ['Write throughput', ['disk.write_bytes'], 'rate'], ['Read operations per second', ['disk.read_ops'], 'number'], ['Write operations per second', ['disk.write_ops'], 'number'], ['I/O utilisation', ['disk.io_util'], 'percent']],
  Network: [['Received', ['net.rx'], 'rate'], ['Sent', ['net.tx'], 'rate'], ['Packets per second', ['net.rx_packets', 'net.tx_packets'], 'number'],
    ['Errors per second', ['net.errors'], 'number'], ['Dropped per second', ['net.dropped'], 'number'], ['Established TCP connections', ['tcp.established'], 'number']],
}

function Facts({ items }: { items: [string, React.ReactNode][] }) {
  return (
    <dl className="panel grid grid-cols-2 gap-3 p-3 md:grid-cols-4">
      {items.map(([k, v]) => <div key={k} className="min-w-0"><dt className="muted text-xs">{k}</dt><dd className="break-words font-medium">{v || '–'}</dd></div>)}
    </dl>
  )
}

export function ServerDetail({ id, canWrite }: { id: string; canWrite: boolean }) {
  const [tab, setTab] = useState('Overview')
  const [range, setRange] = useState('15m')
  const { data: s, error } = useData<Row>(`/servers/${id}`)
  if (error) return <p role="alert">{error}</p>
  if (!s) return <p className="muted">Loading…</p>
  const l: Row = s.latest ?? {}, cpu: Row = l.cpu ?? {}, mem: Row = l.memory ?? {}, sys: Row = s.system ?? {}

  return (
    <Page title={s.name} actions={<><LiveBadge stamp={s} />{charts[tab] && <RangePicker value={range} onChange={setRange} />}</>}>
      <div className="flex flex-wrap items-center gap-3"><Status value={s.status} /><span className="muted">Last heartbeat {when(s.last_heartbeat_at)}</span></div>
      <nav className="flex gap-1 overflow-x-auto" aria-label="Sections">
        {tabs.filter((t) => t !== 'Control' || canWrite).map((t) => <button key={t} aria-current={t === tab ? 'page' : undefined} className={'btn' + (t === tab ? ' btn-primary' : '')} onClick={() => setTab(t)}>{t}</button>)}
      </nav>

      {tab === 'Overview' && <div className="grid gap-3 sm:grid-cols-3">
        <Gauge label="CPU" value={s.cpu} /><Gauge label="Memory" value={s.memory} /><Gauge label="Fullest disk" value={s.disk} />
      </div>}
      {tab === 'Overview' && <Facts items={[['Uptime', duration(s.uptime)],
        ['Network in', bytes(s.rx, '/s')], ['Network out', bytes(s.tx, '/s')], ['Processes', l.process_count], ['IP address', s.ip]]} />}
      {tab === 'CPU' && <div className="grid gap-3 lg:grid-cols-2">
        <Donut title="CPU time" center={pct(cpu.usage)} sub="busy" format={pct} slices={[
          { label: 'User', value: cpu.user ?? 0, color: 'var(--s1)' }, { label: 'System', value: cpu.system ?? 0, color: 'var(--s2)' },
          { label: 'I/O wait', value: cpu.iowait ?? 0, color: 'var(--s4)' }, { label: 'Idle', value: cpu.idle ?? 0, color: 'var(--line)' }]} />
        <Bars title={`Load average per core (${cpu.cores ?? '?'} cores)`} max={100} format={pct}
          rows={[['1 minute', cpu.load1], ['5 minutes', cpu.load5], ['15 minutes', cpu.load15]].map(([label, v]) => ({ label: label as string, value: (100 * (v as number ?? 0)) / (cpu.cores || 1) }))} />
      </div>}
      {tab === 'CPU' && <Facts items={[['Usage', pct(cpu.usage)], ['User', pct(cpu.user)], ['System', pct(cpu.system)], ['Idle', pct(cpu.idle)], ['I/O wait', pct(cpu.iowait)],
        ['Cores', cpu.cores], ['Frequency', cpu.mhz ? `${Math.round(cpu.mhz)} MHz` : '–'], ['Load 1 / 5 / 15', s.latest && `${cpu.load1} / ${cpu.load5} / ${cpu.load15}`]]} />}
      {tab === 'Memory' && <div className="grid gap-3 lg:grid-cols-2">
        <Donut title="RAM" center={pct(s.memory)} sub={bytes(mem.total)} format={(n) => bytes(n)} slices={[
          { label: 'Used', value: mem.used ?? 0, color: level(s.memory ?? 0) },
          { label: 'Cache and buffers', value: Math.max(0, (mem.available ?? 0) - (mem.free ?? 0)), color: 'var(--s1)' },
          { label: 'Free', value: mem.free ?? 0, color: 'var(--line)' }]} />
        <Donut title="Swap" center={mem.swap_total ? pct((100 * mem.swap_used) / mem.swap_total) : 'none'} sub={bytes(mem.swap_total)} format={(n) => bytes(n)} slices={[
          { label: 'Used', value: mem.swap_used ?? 0, color: 'var(--s2)' }, { label: 'Free', value: (mem.swap_total ?? 0) - (mem.swap_used ?? 0), color: 'var(--line)' }]} />
      </div>}
      {tab === 'Memory' && <Facts items={[['Total', bytes(mem.total)], ['Used', bytes(mem.used)], ['Available', bytes(mem.available)], ['Free', bytes(mem.free)],
        ['Cached', bytes(mem.cached)], ['Buffers', bytes(mem.buffers)], ['Swap total', bytes(mem.swap_total)], ['Swap used', `${bytes(mem.swap_used)}${mem.swap_total ? ` (${pct(100 * mem.swap_used / mem.swap_total)})` : ''}`]]} />}
      {tab === 'Storage' && <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {(l.disks ?? []).map((d: Row) => {
          const use = (100 * d.used_bytes) / (d.used_bytes + d.free_bytes || 1)
          return <Donut key={d.mount} title={d.mount} center={use.toFixed(0) + '%'} sub={bytes(d.total_bytes)} format={(n) => bytes(n)}
            slices={[{ label: 'Used', value: d.used_bytes, color: level(use) }, { label: 'Free', value: d.free_bytes, color: 'var(--line)' }]} />
        })}
      </div>}
      {tab === 'Storage' && <Table rows={l.disks} columns={[['Mount', (d) => d.mount], ['Device', (d) => d.device], ['Filesystem', (d) => d.fstype],
        ['Total', (d) => bytes(d.total_bytes)], ['Used', (d) => bytes(d.used_bytes)], ['Free', (d) => bytes(d.free_bytes)],
        ['Usage', (d) => pct(100 * d.used_bytes / (d.used_bytes + d.free_bytes || 1))], ['Inodes', (d) => d.inodes_total ? pct(100 * d.inodes_used / d.inodes_total) : '–'],
        ['Read', (d) => bytes(d.read_bytes, '/s')], ['Write', (d) => bytes(d.write_bytes, '/s')], ['I/O util', (d) => pct(d.io_util)]]} />}
      {tab === 'Network' && <>
        <div className="grid gap-3 lg:grid-cols-2">
          <Donut title="Traffic now" center={bytes((s.rx ?? 0) + (s.tx ?? 0))} sub="per second" format={(n) => bytes(n, '/s')}
            slices={[{ label: 'Received', value: s.rx ?? 0, color: 'var(--s1)' }, { label: 'Sent', value: s.tx ?? 0, color: 'var(--s2)' }]} />
          <Donut title="TCP connections" center={Object.values(l.tcp_states ?? {}).reduce((a: number, v) => a + (v as number), 0)} sub="sockets"
            slices={Object.entries(l.tcp_states ?? {}).sort((a, b) => (b[1] as number) - (a[1] as number)).slice(0, 8)
              .map(([label, value], i) => ({ label, value: value as number, color: `var(--s${i + 1})` }))} />
        </div>
        <Table rows={l.net} columns={[['Interface', (n) => n.iface], ['In', (n) => bytes(n.rx_bytes, '/s')], ['Out', (n) => bytes(n.tx_bytes, '/s')],
          ['Packets in', (n) => n.rx_packets.toFixed(1)], ['Packets out', (n) => n.tx_packets.toFixed(1)],
          ['Errors', (n) => (n.rx_errors + n.tx_errors).toFixed(2)], ['Dropped', (n) => (n.rx_dropped + n.tx_dropped).toFixed(2)]]} />
      </>}
      {charts[tab] && <History path={`/servers/${id}/history`} range={range} charts={charts[tab]} />}

      {tab === 'Processes' && <>
        <p className="muted">{l.process_count ?? 0} running. Top consumers by CPU and memory.</p>
        <div className="grid gap-3 lg:grid-cols-2">
          <Bars title="Top CPU (share of one core)" format={pct} rows={[...s.processes].sort((a: Row, b: Row) => b.cpu - a.cpu).slice(0, 8).map((p: Row) => ({ label: `${p.name} (${p.pid})`, value: p.cpu }))} />
          <Bars title="Top memory" format={(v) => bytes(v)} rows={[...s.processes].sort((a: Row, b: Row) => b.rss - a.rss).slice(0, 8).map((p: Row) => ({ label: `${p.name} (${p.pid})`, value: p.rss }))} />
        </div>
        <Table rows={[...s.processes].sort((a: Row, b: Row) => b.cpu - a.cpu)} columns={[['PID', (p) => p.pid], ['Name', (p) => p.name], ['CPU (of one core)', (p) => pct(p.cpu)],
          ['Memory', (p) => bytes(p.rss)], ['State', (p) => p.state], ['Uptime', (p) => duration(p.uptime_seconds)]]} />
      </>}
      {tab === 'Services' && <Services server={s.id} canWrite={canWrite} />}
      {tab === 'Endpoints' && <Endpoints server={s.id} canWrite={canWrite} />}
      {tab === 'Alerts' && <AlertTable query={`state=all&server=${id}`} canWrite={canWrite} />}
      {tab === 'Security' && <div className="panel p-3"><HealthPanel health={s.health} /></div>}
      {tab === 'Control' && <ControlPanel id={s.id} ip={s.ip} />}
      {tab === 'System' && <Facts items={[['Hostname', sys.hostname], ['Operating system', sys.os], ['Kernel', sys.kernel], ['Architecture', sys.arch],
        ['Uptime', duration(s.uptime)], ['Boot time', sys.boot_time && when(new Date(sys.boot_time * 1000).toISOString())], ['IP addresses', sys.ips?.join(', ')],
        ['CPU model', sys.cpu_model], ['CPU cores', sys.cores], ['RAM', bytes(sys.memory_total)], ['Storage', bytes(s.storage_bytes)],
        ['Virtualisation', sys.virtualization], ['Agent version', s.agent_version], ['Group', s.group_name]]} />}
    </Page>
  )
}

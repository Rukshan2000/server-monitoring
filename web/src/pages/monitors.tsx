import { useState } from 'react'
import { History, RangePicker } from '../charts'
import { Row, useData, when } from '../lib'
import { Field, Modal, Page, Status, Table, useEditor } from '../ui'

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

export function Endpoints({ server, canWrite }: { server?: number; canWrite: boolean }) {
  const list = useData<Row[]>(`/endpoints${server ? `?server=${server}` : ''}`)
  const servers = useData<{ items: Row[] }>('/servers?size=500', false)
  const [shown, setShown] = useState<Row | null>(null)
  const [range, setRange] = useState('1h')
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
      <Table rows={list.data} error={list.error} empty="No endpoints monitored." columns={[
        ['Name', (e) => <button className="underline" onClick={() => setShown(e)}>{e.name}</button>],
        ['Target', (e) => e.target],
        ['State', (e) => <Status value={!e.enabled || e.up == null ? 'pending' : e.up ? 'up' : 'down'} />],
        ['HTTP status', (e) => e.status_code ?? '–'],
        ['Response time', (e) => e.response_ms == null ? '–' : `${Math.round(e.response_ms)} ms`],
        ['Certificate expires', (e) => e.cert_expires_at ? new Date(e.cert_expires_at).toLocaleDateString() : '–'],
        ['Error', (e) => <span title={e.error}>{e.error?.slice(0, 60) ?? ''}</span>],
        ['Checked', (e) => when(e.ts)],
        ['', (e) => canWrite && editor.actions(e)],
      ]} />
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

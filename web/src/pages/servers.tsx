import { useState } from 'react'
import { api, bytes, duration, pct, Row, useData, when } from '../lib'
import { Action, Column, Field, Form, Modal, Page, Status, Table, useEditor } from '../ui'

/** Shows the one-time token as an install command. */
export function InstallInstructions({ token, onClose }: { token: string; onClose: () => void }) {
  const { data } = useData<Row>('/config', false)
  const url = data?.public_url || location.origin
  return (
    <Modal title="Install the agent" onClose={onClose}>
      <p className="mb-2">Run on the server. The token works once and expires in one hour; it is not shown again.</p>
      <pre className="panel mb-3 overflow-x-auto p-2 text-xs">{`curl -fsSL ${url}/install.sh | sudo MONITOR_TOKEN=${token} bash`}</pre>
      <p className="muted mb-1 text-xs">To read the script before running it:</p>
      <pre className="panel mb-3 overflow-x-auto p-2 text-xs">{`curl -fsSLO ${url}/install.sh\nless install.sh\nsudo MONITOR_TOKEN=${token} bash install.sh`}</pre>
      <p className="muted mb-1 text-xs">Manual install, with the agent binary already on the host:</p>
      <pre className="panel overflow-x-auto p-2 text-xs">{`MONITOR_TOKEN=${token} monitor-agent enroll -server ${url}\nmonitor-agent run`}</pre>
    </Modal>
  )
}

export function Servers({ canWrite }: { canWrite: boolean }) {
  const [filter, setFilter] = useState({ q: '', status: '', group: '', tag: '', sort: 'name', desc: false, page: 0 })
  const set = (patch: Partial<typeof filter>) => setFilter({ ...filter, page: 0, ...patch })
  const query = new URLSearchParams(Object.entries(filter).map(([k, v]) => [k, String(v)]))
  const list = useData<{ total: number; items: Row[] }>(`/servers?${query}`)
  const groups = useData<Row[]>('/groups', false)
  const tags = useData<Row[]>('/tags', false)
  const [adding, setAdding] = useState(false)
  const [token, setToken] = useState('')

  const fields: Field[] = [
    { name: 'name', label: 'Name' },
    { name: 'group_id', label: 'Group', optional: true, options: groups.data?.map((g) => [g.id as number, g.name]) ?? [] },
    { name: 'tags', label: 'Tags, comma separated', optional: true },
    { name: 'interval_seconds', label: 'Collection interval (seconds)', type: 'number', optional: true, help: 'Empty uses the default from Settings.' },
  ]
  const editor = useEditor('/servers', fields, list.reload, {},
    (s) => ({ ...s, tags: s.tags.join(', ') }),
    (v) => ({ ...v, tags: String(v.tags ?? '').split(',').map((t) => t.trim()).filter(Boolean) }))

  const sortable = (label: string, key: string) => (
    <button onClick={() => set({ sort: key, desc: filter.sort === key && !filter.desc })}>
      {label}{filter.sort === key ? (filter.desc ? ' ↓' : ' ↑') : ''}
    </button>
  )
  const columns: Column[] = [
    [sortable('Name', 'name'), (s) => <><a href={`#/servers/${s.id}`}>{s.name}</a> {s.tags.map((t: string) => <span key={t} className="panel muted ml-1 px-1 text-xs">{t}</span>)}</>],
    [sortable('Health', 'status'), (s) => <Status value={s.status} />],
    [sortable('IP address', 'ip'), (s) => s.ip || '–'],
    [sortable('OS', 'os'), (s) => s.os ?? '–'],
    [sortable('CPU', 'cpu'), (s) => pct(s.cpu)],
    [sortable('RAM', 'memory'), (s) => pct(s.memory)],
    [sortable('Disk', 'disk'), (s) => pct(s.disk)],
    ['Network in / out', (s) => `${bytes(s.rx, '/s')} / ${bytes(s.tx, '/s')}`],
    [sortable('Uptime', 'uptime'), (s) => duration(s.uptime)],
    [sortable('Last heartbeat', 'heartbeat'), (s) => when(s.last_heartbeat_at)],
  ]
  if (canWrite) {
    columns.push(['', (s) => editor.actions(s)])
  }
  const pages = Math.ceil((list.data?.total ?? 0) / 25)

  return (
    <Page title="Servers" actions={canWrite && <button className="btn btn-primary" onClick={() => setAdding(true)}>Register server</button>}>
      <div className="flex flex-wrap gap-2">
        <input aria-label="Search" placeholder="Search name, IP or OS" value={filter.q} onChange={(e) => set({ q: e.target.value })} />
        <select aria-label="Health" value={filter.status} onChange={(e) => set({ status: e.target.value })}>
          <option value="">All health</option>
          {['online', 'warning', 'critical', 'offline', 'pending'].map((s) => <option key={s}>{s}</option>)}
        </select>
        <select aria-label="Group" value={filter.group} onChange={(e) => set({ group: e.target.value })}>
          <option value="">All groups</option>
          {groups.data?.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
        </select>
        <select aria-label="Tag" value={filter.tag} onChange={(e) => set({ tag: e.target.value })}>
          <option value="">All tags</option>
          {tags.data?.map((t) => <option key={t.name}>{t.name}</option>)}
        </select>
      </div>
      <Table rows={list.data?.items} error={list.error} columns={columns} empty="No servers match." />
      {pages > 1 && (
        <div className="flex items-center gap-2">
          <button className="btn" disabled={filter.page === 0} onClick={() => setFilter({ ...filter, page: filter.page - 1 })}>Previous</button>
          <span className="muted">Page {filter.page + 1} of {pages} · {list.data?.total} servers</span>
          <button className="btn" disabled={filter.page + 1 >= pages} onClick={() => setFilter({ ...filter, page: filter.page + 1 })}>Next</button>
        </div>
      )}
      {editor.dialog}
      {adding && (
        <Modal title="Register server" onClose={() => setAdding(false)}>
          <Form fields={[{ name: 'name', label: 'Name' }]} label="Create" submit={async (v) => {
            const res = await api('/servers', 'POST', v)
            setAdding(false)
            setToken(res.enrollment_token)
            list.reload()
          }} />
        </Modal>
      )}
      {token && <InstallInstructions token={token} onClose={() => setToken('')} />}
    </Page>
  )
}

export function Agents({ canWrite }: { canWrite: boolean }) {
  const list = useData<{ items: Row[] }>('/servers?size=500')
  const [token, setToken] = useState('')
  return (
    <Page title="Agent management">
      <Table rows={list.data?.items} error={list.error} columns={[
        ['Server', (s) => <a href={`#/servers/${s.id}`}>{s.name}</a>],
        ['Connection', (s) => <Status value={s.status === 'warning' || s.status === 'critical' ? 'online' : s.status} />],
        ['Version', (s) => s.agent_version ?? 'not installed'],
        ['Registered', (s) => when(s.registered_at)],
        ['Last heartbeat', (s) => when(s.last_heartbeat_at)],
        ['', (s) => canWrite && (
          <span className="flex gap-1">
            <button className="btn" onClick={async () => {
              try { setToken((await api(`/servers/${s.id}/enrollment`, 'POST')).enrollment_token) } catch (e) { alert((e as Error).message) }
            }}>Install / rotate token</button>
            <Action label="Revoke" path={`/servers/${s.id}/revoke`} confirm={`Cut off the agent on ${s.name}?`} done={list.reload} />
          </span>
        )],
      ]} />
      <p className="muted">Agents update themselves daily from signed releases.</p>
      <div className="panel p-3">
        <h2 className="mb-1 font-semibold">Uninstall an agent</h2>
        <p className="muted mb-2">Run on the server you want to stop monitoring. Then delete it on the Servers page to discard its history.</p>
        <pre className="overflow-x-auto text-xs">{`curl -fsSL ${location.origin}/uninstall.sh | sudo bash`}</pre>
      </div>
      {token && <InstallInstructions token={token} onClose={() => setToken('')} />}
    </Page>
  )
}

export function Groups({ canWrite }: { canWrite: boolean }) {
  const groups = useData<Row[]>('/groups')
  const editor = useEditor('/groups', [{ name: 'name', label: 'Name' }], groups.reload)
  return (
    <Page title="Server groups" actions={canWrite && editor.add}>
      <Table rows={groups.data} error={groups.error} columns={[
        ['Name', (g) => g.name], ['Servers', (g) => g.servers], ['', (g) => canWrite && editor.actions(g)],
      ]} />
      <p className="muted">Assign servers to groups and add tags on the Servers page.</p>
      {editor.dialog}
    </Page>
  )
}

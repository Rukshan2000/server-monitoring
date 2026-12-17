import { useState } from 'react'
import { api, Me, Row, useData, when } from '../lib'
import { Action, Field, Form, Modal, Page, Table, useEditor } from '../ui'

export function Settings({ me }: { me: Me }) {
  const admin = me.permissions.includes('settings.manage')
  const canWrite = me.permissions.includes('monitoring.write')
  const settings = useData<Row[]>('/settings', false)
  const windows = useData<Row[]>('/maintenance', false)
  const servers = useData<{ items: Row[] }>('/servers?size=500', false)
  const groups = useData<Row[]>('/groups', false)
  const [saved, setSaved] = useState(false)
  const fields: Field[] = [
    { name: 'name', label: 'Reason' },
    { name: 'starts_at', label: 'Starts', type: 'datetime-local' },
    { name: 'ends_at', label: 'Ends', type: 'datetime-local' },
    { name: 'server_id', label: 'Only this server', optional: true, options: servers.data?.items.map((s) => [s.id as number, s.name]) ?? [] },
    { name: 'group_id', label: 'Only this group', optional: true, options: groups.data?.map((g) => [g.id as number, g.name]) ?? [] },
  ]
  const editor = useEditor('/maintenance', fields, windows.reload)
  return (
    <Page title="Monitoring settings">
      <div className="panel max-w-lg p-4">
        {!settings.data ? <p className="muted">Loading…</p> : admin ? (
          <Form initial={settings.data[0]} fields={[
            { name: 'default_interval', label: 'Default collection interval (seconds)', type: 'number' },
            { name: 'offline_after', label: 'Server is offline after (seconds without a heartbeat)', type: 'number' },
            { name: 'raw_hours', label: 'Keep raw samples (hours, minimum 48)', type: 'number' },
            { name: 'rollup_1m_days', label: 'Keep 1-minute summaries (days)', type: 'number' },
            { name: 'rollup_1h_days', label: 'Keep 1-hour summaries (days)', type: 'number' },
          ]} submit={async (v) => { setSaved(false); await api('/settings', 'PUT', v); setSaved(true) }} />
        ) : (
          <p>Collection every {settings.data[0].default_interval}s. Raw samples kept {settings.data[0].raw_hours}h. Only an admin can change these.</p>
        )}
        {saved && <p role="status" className="mt-2">Saved.</p>}
      </div>
      <div className="flex items-center gap-2"><h2 className="mr-auto font-semibold">Maintenance windows</h2>{canWrite && editor.add}</div>
      <p className="muted">Alerts raised inside a window are recorded but send no notifications.</p>
      <Table rows={windows.data} error={windows.error} columns={[
        ['Reason', (w) => w.name], ['Starts', (w) => when(w.starts_at)], ['Ends', (w) => when(w.ends_at)],
        ['Applies to', (w) => w.server ?? w.group_name ?? 'all servers'], ['', (w) => canWrite && editor.actions(w, false)],
      ]} />
      {editor.dialog}
    </Page>
  )
}

const rolesFor = (super_: boolean): Field => ({ name: 'role', label: 'Role', options: [...(super_ ? [['superadmin', 'Super admin']] : []), ['admin', 'Admin'], ['operator', 'Operator'], ['viewer', 'Viewer']] as [string, string][] })

/** API keys for tools such as the MCP server. A key acts as its user; the key is shown once. */
function ApiKeys({ users }: { users: Row[] }) {
  const list = useData<Row[]>('/keys', false)
  const [adding, setAdding] = useState(false)
  const [token, setToken] = useState('')
  return (
    <>
      <h3 style={{ marginTop: '2rem' }}>API keys</h3>
      <div className="flex gap-1" style={{ marginBottom: '.5rem' }}>
        <button className="btn btn-primary" onClick={() => setAdding(true)}>Create key</button>
      </div>
      <Table rows={list.data} error={list.error} empty="No API keys." columns={[
        ['Name', (k) => k.name], ['Acts as', (k) => `${k.user} (${k.role})`], ['Created', (k) => when(k.created_at)],
        ['Last used', (k) => (k.last_used_at ? when(k.last_used_at) : 'never')],
        ['', (k) => <Action label="Revoke" method="DELETE" path={`/keys/${k.id}`} confirm="Revoke this key? Anything using it stops working." done={list.reload} />],
      ]} />
      {adding && (
        <Modal title="Create API key" onClose={() => setAdding(false)}>
          <Form label="Create" fields={[
            { name: 'name', label: 'Name, e.g. claude-mcp' },
            { name: 'user_id', label: 'Acts as user (its role limits what the key can do)', options: users.filter((u) => !u.disabled).map((u) => [u.id, `${u.email} (${u.role})`]) },
          ]} submit={async (v) => {
            const r = await api<{ token: string }>('/keys', 'POST', { name: v.name, user_id: Number(v.user_id) })
            setAdding(false)
            setToken(r.token)
            list.reload()
          }} />
        </Modal>
      )}
      {token && (
        <Modal title="Copy your key now" onClose={() => setToken('')}>
          <p>This key is shown only once. Store it somewhere safe.</p>
          <input readOnly value={token} style={{ width: '100%' }} onFocus={(e) => e.target.select()} />
        </Modal>
      )}
    </>
  )
}

export function Users({ me }: { me: Me }) {
  const isSuper = me.permissions.includes('apikeys.manage')
  const roles = rolesFor(isSuper)
  const list = useData<Row[]>('/users', false)
  const [editing, setEditing] = useState<Row | null>(null)
  return (
    <Page title="User management" actions={<button className="btn btn-primary" onClick={() => setEditing({})}>Add</button>}>
      <Table rows={list.data} error={list.error} columns={[
        ['Email', (u) => u.email], ['Role', (u) => u.role], ['State', (u) => u.disabled ? 'disabled' : 'active'],
        ['', (u) => u.id !== me.id && (isSuper || u.role !== 'superadmin') && <button className="btn" onClick={() => setEditing(u)}>Edit</button>],
      ]} />
      {editing && (
        <Modal title={editing.id ? editing.email : 'Add user'} onClose={() => setEditing(null)}>
          <Form initial={editing.id ? { role: editing.role, disabled: editing.disabled } : {}} fields={editing.id
            ? [roles, { name: 'disabled', label: 'Disabled', type: 'checkbox' }, { name: 'password', label: 'New password', type: 'password', optional: true }]
            : [{ name: 'email', label: 'Email', type: 'email' }, { name: 'password', label: 'Password (12+ characters)', type: 'password' }, roles]}
            submit={async (v) => {
              if (v.password === '') delete v.password
              await api(editing.id ? `/users/${editing.id}` : '/users', editing.id ? 'PATCH' : 'POST', v)
              setEditing(null)
              list.reload()
            }} />
        </Modal>
      )}
      {isSuper && <ApiKeys users={list.data ?? []} />}
    </Page>
  )
}

export function Audit() {
  const [before, setBefore] = useState(0)
  const list = useData<Row[]>(`/audit?before=${before}`, false)
  return (
    <Page title="Audit log">
      <Table rows={list.data} error={list.error} columns={[
        ['Time', (a) => when(a.at)], ['User ID', (a) => a.user_id ?? 'system'], ['Action', (a) => a.action], ['Target', (a) => a.target], ['IP', (a) => a.ip],
      ]} />
      <div className="flex gap-2">
        {before > 0 && <button className="btn" onClick={() => setBefore(0)}>Newest</button>}
        {list.data?.length === 100 && <button className="btn" onClick={() => setBefore(list.data![99].id)}>Older</button>}
      </div>
    </Page>
  )
}

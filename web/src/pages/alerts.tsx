import { useState } from 'react'
import { api, Row, useData, when } from '../lib'
import { Action, Field, Form, Modal, Page, Status, Table, useEditor } from '../ui'

export function AlertTable({ query, canWrite }: { query: string; canWrite: boolean }) {
  const list = useData<Row[]>(`/alerts?${query}`)
  const people = useData<Row[]>(canWrite ? '/assignees' : null, false)
  return (
    <Table rows={list.data} error={list.error} empty="No alerts." columns={[
      ['Severity', (a) => <Status value={a.severity} />],
      ['Server', (a) => a.server_id ? <a href={`#/servers/${a.server_id}`}>{a.server}</a> : '–'],
      ['Alert', (a) => <>{a.summary}{a.suppressed && <span className="muted"> (in maintenance)</span>}</>],
      ['Started', (a) => when(a.started_at)],
      ['Resolved', (a) => a.resolved_at ? when(a.resolved_at) : <strong>firing</strong>],
      ['Acknowledged', (a) => a.acknowledged_at ? a.acknowledged_by
        : canWrite && !a.resolved_at && <Action label="Acknowledge" path={`/alerts/${a.id}/acknowledge`} done={list.reload} />],
      ['Assigned', (a) => canWrite ? (
        <select aria-label="Assignee" value={a.assigned_to ?? ''} onChange={async (e) => {
          try { await api(`/alerts/${a.id}/assign`, 'POST', { user_id: e.target.value ? Number(e.target.value) : null }); list.reload() } catch (err) { alert((err as Error).message) }
        }}>
          <option value="">Nobody</option>
          {people.data?.map((p) => <option key={p.id} value={p.id}>{p.email}</option>)}
        </select>
      ) : a.assignee ?? '–'],
    ]} />
  )
}

export function Alerts({ canWrite }: { canWrite: boolean }) {
  const [state, setState] = useState('open')
  return (
    <Page title="Alert center" actions={
      <select aria-label="Show" value={state} onChange={(e) => setState(e.target.value)}>
        <option value="open">Active</option><option value="resolved">History</option><option value="all">All</option>
      </select>
    }>
      <AlertTable query={`state=${state}`} canWrite={canWrite} />
    </Page>
  )
}

export function Rules({ canWrite }: { canWrite: boolean }) {
  const list = useData<Row[]>('/rules', false)
  const metrics = useData<Row[]>('/metrics', false)
  const servers = useData<{ items: Row[] }>('/servers?size=500', false)
  const groups = useData<Row[]>('/groups', false)
  const fields: Field[] = [
    { name: 'name', label: 'Name' },
    { name: 'metric', label: 'Metric', options: metrics.data?.map((m) => [m.key as string, `${m.key} (${m.unit})`]) ?? [] },
    { name: 'comparator', label: 'Condition', options: ['>', '>=', '<', '<=', '='].map((c) => [c, c]) },
    { name: 'threshold', label: 'Threshold', type: 'number', help: 'service.active and endpoint.up are 1 or 0: use "< 1" for down.' },
    { name: 'for_seconds', label: 'Must hold for (seconds)', type: 'number' },
    { name: 'interval_seconds', label: 'Evaluate every (seconds)', type: 'number' },
    { name: 'severity', label: 'Severity', options: [['warning', 'Warning'], ['critical', 'Critical']] },
    { name: 'server_id', label: 'Only this server', optional: true, options: servers.data?.items.map((s) => [s.id as number, s.name]) ?? [] },
    { name: 'group_id', label: 'Only this group', optional: true, options: groups.data?.map((g) => [g.id as number, g.name]) ?? [] },
    { name: 'enabled', label: 'Enabled', type: 'checkbox' },
  ]
  const editor = useEditor('/rules', fields, list.reload, { comparator: '>', for_seconds: 0, interval_seconds: 30, severity: 'warning', enabled: true })
  const scope = (r: Row) => servers.data?.items.find((s) => s.id === r.server_id)?.name ?? groups.data?.find((g) => g.id === r.group_id)?.name ?? 'all servers'
  return (
    <Page title="Alert rules" actions={canWrite && editor.add}>
      <Table rows={list.data} error={list.error} columns={[
        ['Name', (r) => r.name], ['Condition', (r) => `${r.metric} ${r.comparator} ${r.threshold}${r.for_seconds ? ` for ${r.for_seconds}s` : ''}`],
        ['Severity', (r) => <Status value={r.severity} />], ['Applies to', scope], ['Enabled', (r) => r.enabled ? 'yes' : 'no'],
        ['', (r) => canWrite && editor.actions(r)],
      ]} />
      {editor.dialog}
    </Page>
  )
}

const channelFields = (editing: boolean): Field[] => {
  const only = (kind: string) => (v: Row) => v.kind === kind && (!editing || v.replace)
  return [
    { name: 'name', label: 'Name' },
    ...(editing ? [{ name: 'replace', label: 'Replace connection settings', type: 'checkbox' } as Field]
      : [{ name: 'kind', label: 'Type', options: [['email', 'Email (SMTP)'], ['telegram', 'Telegram'], ['slack', 'Slack']] } as Field]),
    { name: 'host', label: 'SMTP host', show: only('email') },
    { name: 'port', label: 'Port (465 or 587)', type: 'number', show: only('email') },
    { name: 'username', label: 'Username', optional: true, show: only('email') },
    { name: 'password', label: 'Password', type: 'password', optional: true, show: only('email') },
    { name: 'from', label: 'From address', type: 'email', show: only('email') },
    { name: 'to', label: 'Recipients, comma separated', show: only('email') },
    { name: 'bot_token', label: 'Bot token', type: 'password', show: only('telegram') },
    { name: 'chat_id', label: 'Chat ID', show: only('telegram') },
    { name: 'webhook_url', label: 'Webhook URL', type: 'password', show: only('slack') },
    { name: 'min_severity', label: 'Send', options: [['warning', 'Warnings and critical'], ['critical', 'Critical only']] },
    { name: 'enabled', label: 'Enabled', type: 'checkbox' },
  ]
}

export function Channels() {
  const list = useData<Row[]>('/channels', false)
  const [editing, setEditing] = useState<Row | null>(null)
  return (
    <Page title="Notification channels" actions={<button className="btn btn-primary" onClick={() => setEditing({})}>Add</button>}>
      <Table rows={list.data} error={list.error} empty="No channels: alerts appear only in the dashboard." columns={[
        ['Name', (c) => c.name], ['Type', (c) => c.kind], ['Sends', (c) => c.min_severity === 'critical' ? 'critical only' : 'all'],
        ['Enabled', (c) => c.enabled ? 'yes' : 'no'], ['Last delivery error', (c) => c.last_error ?? '–'],
        ['', (c) => (
          <span className="flex gap-1">
            <Action label="Send test" path={`/channels/${c.id}/test`} done={() => alert('Test message sent.')} />
            <button className="btn" onClick={() => setEditing(c)}>Edit</button>
            <Action label="Delete" method="DELETE" path={`/channels/${c.id}`} confirm="Delete this channel?" done={list.reload} />
          </span>
        )],
      ]} />
      {editing && (
        <Modal title={editing.id ? 'Edit channel' : 'Add channel'} onClose={() => setEditing(null)}>
          <Form fields={channelFields(!!editing.id)} initial={editing.id ? editing : { min_severity: 'warning', enabled: true }} submit={async (v) => {
            const { name, enabled, min_severity, replace, kind: chosen, to, ...config } = v
            const kind = editing.kind ?? chosen
            const hasConfig = !editing.id || replace
            await api(editing.id ? `/channels/${editing.id}` : '/channels', editing.id ? 'PUT' : 'POST', {
              name, enabled, min_severity, kind,
              config: hasConfig ? { ...config, port: config.port ?? 0, to: to ? String(to).split(',').map((s: string) => s.trim()) : [] } : null,
            })
            setEditing(null)
            list.reload()
          }} />
        </Modal>
      )}
    </Page>
  )
}

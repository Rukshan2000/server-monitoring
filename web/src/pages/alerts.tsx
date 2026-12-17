import { useEffect, useState } from 'react'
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
      : [{ name: 'kind', label: 'Type', options: [['email', 'Email (SMTP)'], ['telegram', 'Telegram'], ['slack', 'Slack'], ['whatsapp', 'WhatsApp']] } as Field]),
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


/** Shows whether the WhatsApp bot number is linked and, if not, the QR code to scan (WhatsApp > Linked devices). */
function WhatsAppLink() {
  const { data, error, reload } = useData<{ state: string; qr: string | null; number: string | null }>('/whatsapp', false)
  useEffect(() => { const t = window.setInterval(reload, 5000); return () => clearInterval(t) }, [reload])
  if (error && !data) return <p className="muted">WhatsApp: {error}</p>
  if (!data) return null
  return (
    <div className="card" style={{ marginBottom: '1rem' }}>
      <h3>WhatsApp bot number</h3>
      {data.state === 'ready' ? <p>Linked: +{data.number}. Add a "WhatsApp" channel with the numbers to notify.</p>
        : data.qr ? <><p>Not linked. On the bot phone open WhatsApp &gt; Linked devices &gt; Link a device and scan:</p><img src={data.qr} alt="WhatsApp QR code" width={260} height={260} /></>
        : <p>Status: {data.state}. A QR code appears here shortly if the number needs linking.</p>}
    </div>
  )
}

const recipientFields: Field[] = [
  { name: 'name', label: 'Name' },
  { name: 'number', label: 'WhatsApp number with country code, e.g. +94771234567' },
  { name: 'critical', label: 'Critical alerts', type: 'checkbox' },
  { name: 'warning', label: 'Warning alerts', type: 'checkbox' },
  { name: 'recovery', label: 'Recoveries ("RECOVERED")', type: 'checkbox' },
  { name: 'logins', label: 'SSH logins (can be noisy)', type: 'checkbox' },
  { name: 'enabled', label: 'Enabled', type: 'checkbox' },
]

/** Who gets WhatsApp messages, and which kinds each person wants. Needs a WhatsApp channel to deliver. */
function Recipients() {
  const list = useData<Row[]>('/recipients', false)
  const [editing, setEditing] = useState<Row | null>(null)
  const yes = (v: boolean) => (v ? 'yes' : '–')
  return (
    <>
      <h3 style={{ marginTop: '2rem' }}>WhatsApp recipients</h3>
      <div className="flex gap-1" style={{ marginBottom: '.5rem' }}>
        <button className="btn btn-primary" onClick={() => setEditing({})}>Add person</button>
      </div>
      <Table rows={list.data} error={list.error} empty="No recipients yet. Add a person, and create a WhatsApp channel (above) to send to them." columns={[
        ['Name', (r) => r.name], ['Number', (r) => r.number], ['Critical', (r) => yes(r.critical)], ['Warning', (r) => yes(r.warning)],
        ['Recovery', (r) => yes(r.recovery)], ['SSH logins', (r) => yes(r.logins)], ['Enabled', (r) => yes(r.enabled)],
        ['', (r) => (
          <span className="flex gap-1">
            <button className="btn" onClick={() => setEditing(r)}>Edit</button>
            <Action label="Delete" method="DELETE" path={`/recipients/${r.id}`} confirm="Delete this person?" done={list.reload} />
          </span>
        )],
      ]} />
      {editing && (
        <Modal title={editing.id ? 'Edit person' : 'Add person'} onClose={() => setEditing(null)}>
          <Form fields={recipientFields} initial={editing.id ? editing : { critical: true, warning: true, recovery: true, logins: false, enabled: true }} submit={async (v) => {
            await api(editing.id ? `/recipients/${editing.id}` : '/recipients', editing.id ? 'PUT' : 'POST', v)
            setEditing(null)
            list.reload()
          }} />
        </Modal>
      )}
    </>
  )
}

export function Channels() {
  const list = useData<Row[]>('/channels', false)
  const [editing, setEditing] = useState<Row | null>(null)
  return (
    <Page title="Notification channels" actions={<button className="btn btn-primary" onClick={() => setEditing({})}>Add</button>}>
      <WhatsAppLink />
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
      <Recipients />
    </Page>
  )
}

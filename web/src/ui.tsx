import { FormEvent, ReactNode, useState } from 'react'
import { api, Row } from './lib'

const statusStyle: Record<string, [string, string]> = {
  online: ['var(--good)', '●'], up: ['var(--good)', '●'], active: ['var(--good)', '●'],
  warning: ['var(--warn)', '▲'], critical: ['var(--crit)', '■'], offline: ['var(--crit)', '✕'], down: ['var(--crit)', '✕'],
  failed: ['var(--crit)', '✕'], inactive: ['var(--warn)', '○'], 'not-found': ['var(--warn)', '?'], pending: ['var(--muted)', '○'],
}

/** Status is always a shape and a word, never colour alone. */
export function Status({ value }: { value: string }) {
  const [color, mark] = statusStyle[value] ?? ['var(--muted)', '○']
  return <span><span aria-hidden style={{ color }}>{mark}</span> {value}</span>
}

export function Page({ title, actions, children }: { title: string; actions?: ReactNode; children: ReactNode }) {
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <h1 className="mr-auto text-lg font-semibold">{title}</h1>
        {actions}
      </div>
      {children}
    </div>
  )
}

export type Column = [header: ReactNode, cell: (row: Row) => ReactNode]

export function Table({ rows, columns, error, empty = 'Nothing here yet.' }: { rows?: Row[]; columns: Column[]; error?: string; empty?: string }) {
  if (error) return <p role="alert" className="panel p-4" style={{ color: 'var(--crit)' }}>{error}</p>
  return (
    <div className="panel overflow-x-auto">
      <table>
        <thead><tr>{columns.map(([h], i) => <th key={i}>{h}</th>)}</tr></thead>
        <tbody>
          {rows?.map((row, i) => <tr key={row.id ?? i}>{columns.map(([, cell], j) => <td key={j}>{cell(row)}</td>)}</tr>)}
          {!rows?.length && <tr><td colSpan={columns.length} className="muted">{rows ? empty : 'Loading…'}</td></tr>}
        </tbody>
      </table>
    </div>
  )
}

export function Modal({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  return (
    <div className="fixed inset-0 z-10 flex items-start justify-center overflow-y-auto bg-black/50 p-4" onKeyDown={(e) => e.key === 'Escape' && onClose()}>
      <div role="dialog" aria-modal="true" aria-label={title} className="panel w-full max-w-lg p-4">
        <div className="mb-3 flex items-center">
          <h2 className="mr-auto font-semibold">{title}</h2>
          <button className="btn" onClick={onClose}>Close</button>
        </div>
        {children}
      </div>
    </div>
  )
}

export type Field = {
  name: string
  label: string
  type?: 'text' | 'number' | 'password' | 'email' | 'checkbox' | 'datetime-local'
  options?: [value: string | number, label: string][]
  optional?: boolean
  help?: string
  show?: (values: Row) => boolean
}

/** A form described by its fields. Empty optional numbers and selects are sent as null. */
export function Form({ fields, initial = {}, submit, label = 'Save' }: {
  fields: Field[]; initial?: Row; submit: (values: Row) => Promise<unknown>; label?: string
}) {
  const [values, setValues] = useState<Row>(initial)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const shown = fields.filter((f) => !f.show || f.show(values))

  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    const out: Row = {}
    for (const f of shown) {
      let v = values[f.name]
      if (f.type === 'checkbox') v = !!v
      else if (v === undefined || v === '') v = f.type === 'number' || f.options ? null : ''
      else if (f.type === 'number' || (f.options && typeof f.options.find(([o]) => o !== '')?.[0] === 'number')) v = Number(v)
      else if (f.type === 'datetime-local') v = new Date(v).toISOString()
      out[f.name] = v
    }
    try { await submit(out) } catch (err) { setError((err as Error).message) } finally { setBusy(false) }
  }

  return (
    <form onSubmit={onSubmit} className="space-y-3">
      {shown.map((f) => {
        const common = {
          id: f.name, name: f.name, required: !f.optional && f.type !== 'checkbox',
          onChange: (e: { target: HTMLInputElement | HTMLSelectElement }) =>
            setValues({ ...values, [f.name]: f.type === 'checkbox' ? (e.target as HTMLInputElement).checked : e.target.value }),
        }
        return (
          <label key={f.name} className={f.type === 'checkbox' ? 'flex items-center gap-2' : 'block'}>
            {f.type === 'checkbox' && <input {...common} type="checkbox" checked={!!values[f.name]} />}
            <span className={f.type === 'checkbox' ? '' : 'muted mb-1 block text-xs'}>{f.label}</span>
            {f.options ? (
              <select {...common} className="w-full" value={values[f.name] ?? ''}>
                <option value="">{f.optional ? 'Any / none' : 'Choose…'}</option>
                {f.options.map(([v, text]) => <option key={v} value={v}>{text}</option>)}
              </select>
            ) : f.type !== 'checkbox' && (
              <input {...common} className="w-full" type={f.type ?? 'text'} step="any" value={values[f.name] ?? ''} autoComplete={f.type === 'password' ? 'new-password' : 'off'} />
            )}
            {f.help && <span className="muted mt-1 block text-xs">{f.help}</span>}
          </label>
        )
      })}
      {error && <p role="alert" style={{ color: 'var(--crit)' }}>{error}</p>}
      <button className="btn btn-primary" disabled={busy}>{label}</button>
    </form>
  )
}

/** A button that confirms, calls the API and reports failures. */
export function Action({ label, path, method = 'POST', body, confirm: question, done }: {
  label: string; path: string; method?: string; body?: unknown; confirm?: string; done?: () => void
}) {
  return (
    <button className="btn" onClick={async () => {
      if (question && !window.confirm(question)) return
      try { await api(path, method, body); done?.() } catch (e) { window.alert((e as Error).message) }
    }}>{label}</button>
  )
}

/** List page with create and edit dialogs and delete: most configuration screens. */
export function useEditor(path: string, fields: Field[], reload: () => void, defaults: Row = {}, toForm: (row: Row) => Row = (r) => r, toBody: (v: Row) => unknown = (v) => v) {
  const [editing, setEditing] = useState<Row | null>(null)
  const dialog = editing && (
    <Modal title={editing.id ? 'Edit' : 'Add'} onClose={() => setEditing(null)}>
      <Form fields={fields} initial={editing.id ? toForm(editing) : defaults} submit={async (v) => {
        await api(editing.id ? `${path}/${editing.id}` : path, editing.id ? 'PUT' : 'POST', toBody(v))
        setEditing(null)
        reload()
      }} />
    </Modal>
  )
  return {
    dialog,
    add: <button className="btn btn-primary" onClick={() => setEditing({})}>Add</button>,
    actions: (row: Row, edit = true) => (
      <span className="flex gap-1">
        {edit && <button className="btn" onClick={() => setEditing(row)}>Edit</button>}
        <Action label="Delete" method="DELETE" path={`${path}/${row.id}`} confirm="Delete this? It cannot be undone." done={reload} />
      </span>
    ),
  }
}

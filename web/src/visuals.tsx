import { ReactNode, useEffect, useState } from 'react'
import { Series } from './charts'

export const level = (v: number) => (v >= 90 ? 'var(--crit)' : v >= 75 ? 'var(--warn)' : 'var(--good)')

export type Slice = { label: string; value: number; color: string }

/** Donut with a written legend, so colour is never the only key. */
export function Donut({ title, slices, center, sub, format = String }: {
  title: string; slices: Slice[]; center: ReactNode; sub?: string; format?: (v: number) => string
}) {
  const total = slices.reduce((a, s) => a + Math.max(0, s.value), 0)
  const shown = slices.filter((s) => s.value > 0)
  const gap = shown.length > 1 ? 0.8 : 0
  let at = 0
  return (
    <figure className="panel p-3">
      <figcaption className="mb-2 font-medium">{title}</figcaption>
      <div className="flex flex-wrap items-center justify-center gap-4">
        <svg viewBox="0 0 120 120" className="w-32 flex-none" role="img" aria-label={`${title}: ${shown.map((s) => `${s.label} ${format(s.value)}`).join(', ') || 'no data'}`}>
          <circle cx="60" cy="60" r="48" fill="none" stroke="var(--line)" strokeWidth="14" />
          {shown.map((s) => {
            const size = (100 * s.value) / total
            const start = at
            at += size
            return (
              <circle key={s.label} className="arc" cx="60" cy="60" r="48" fill="none" stroke={s.color} strokeWidth="14" pathLength={100}
                strokeDasharray={`${Math.max(0.5, size - gap)} 100`} strokeDashoffset={-start} transform="rotate(-90 60 60)">
                <title>{`${s.label}: ${format(s.value)}`}</title>
              </circle>
            )
          })}
          <text x="60" y={sub ? 60 : 66} textAnchor="middle" fontSize="20" fontWeight="650" fill="currentColor">{center}</text>
          {sub && <text x="60" y="76" textAnchor="middle" fontSize="10" fill="var(--muted)">{sub}</text>}
        </svg>
        <ul className="min-w-28 flex-1 space-y-1 text-xs">
          {slices.map((s) => (
            <li key={s.label} className="flex items-center gap-2">
              <span aria-hidden className="size-2 flex-none rounded-full" style={{ background: s.color }} />
              <span className="mr-auto">{s.label}</span>
              <strong>{format(s.value)}</strong>
            </li>
          ))}
        </ul>
      </div>
    </figure>
  )
}

/** Concentric rings, outermost first: CPU, memory, disk at a glance. */
export function Rings({ values }: { values: [label: string, value: number | null, color: string][] }) {
  return (
    <svg viewBox="0 0 100 100" className="size-24 flex-none" role="img" aria-label={values.map(([l, v]) => `${l} ${v == null ? 'no data' : v.toFixed(0) + '%'}`).join(', ')}>
      {values.map(([label, v, color], i) => (
        <g key={label} transform="rotate(-90 50 50)">
          <circle cx="50" cy="50" r={44 - i * 12} fill="none" stroke="var(--line)" strokeWidth="8" />
          <circle className="arc" cx="50" cy="50" r={44 - i * 12} fill="none" stroke={color} strokeWidth="8" strokeLinecap="round" pathLength={100}
            strokeDasharray={`${Math.max(v == null ? 0 : 0.6, Math.min(100, v ?? 0))} 100`}>
            <title>{`${label}: ${v == null ? 'no data' : v.toFixed(1) + '%'}`}</title>
          </circle>
        </g>
      ))}
    </svg>
  )
}

export function Spark({ points, color, label }: { points: number[]; color: string; label: string }) {
  if (points.length < 2) return <div className="muted h-8 text-xs">collecting {label}…</div>
  const top = Math.max(...points) * 1.15 || 1
  const line = points.map((v, i) => `${(100 * i) / (points.length - 1)},${30 - (28 * v) / top}`).join(' ')
  return (
    <svg viewBox="0 0 100 30" preserveAspectRatio="none" className="h-8 w-full" role="img" aria-label={`${label} trend`}>
      <polygon points={`0,30 ${line} 100,30`} fill={color} opacity="0.18" />
      <polyline points={line} fill="none" stroke={color} strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
    </svg>
  )
}

/** Ranked horizontal bars. */
export function Bars({ title, rows, format, max }: {
  title: string; rows: { label: string; value: number; href?: string }[]; format: (v: number) => string; max?: number
}) {
  const top = max ?? (Math.max(...rows.map((r) => r.value), 0) || 1)
  return (
    <figure className="panel p-3">
      <figcaption className="mb-2 font-medium">{title}</figcaption>
      {!rows.length && <p className="muted py-4 text-center">No data.</p>}
      <ol className="space-y-2">
        {rows.map((r) => (
          <li key={r.label} className="text-xs">
            <div className="flex gap-2">
              {r.href ? <a className="mr-auto truncate" href={r.href}>{r.label}</a> : <span className="mr-auto truncate">{r.label}</span>}
              <strong>{format(r.value)}</strong>
            </div>
            <div className="mt-1 h-1.5 rounded" style={{ background: 'var(--line)' }}>
              <div className="bar h-full rounded" style={{ width: `${Math.min(100, (100 * r.value) / top)}%`, background: max === 100 ? level(r.value) : 'var(--s1)' }} />
            </div>
          </li>
        ))}
      </ol>
    </figure>
  )
}

/** One row per server, one cell per time step; darker means busier. */
export function Heatmap({ title, data }: { title: string; data: Series[] }) {
  const times = [...new Set(data.flatMap((s) => s.points.map((p) => p[0])))].sort((a, b) => a - b).slice(-60)
  return (
    <figure className="panel min-w-0 p-3">
      <figcaption className="mb-2 flex items-center font-medium">
        <span className="mr-auto">{title}</span>
        <span className="muted flex items-center gap-1 text-xs font-normal">
          0%{[0, 25, 50, 75, 100].map((v) => <span key={v} className="size-3 rounded-sm" style={{ background: heat(v) }} />)}100%
        </span>
      </figcaption>
      {!data.length && <p className="muted py-6 text-center">No data in this range.</p>}
      <div className="max-h-72 space-y-1 overflow-auto">
        {data.map((s) => {
          const byTime = new Map(s.points.map((p) => [p[0], p[1]]))
          return (
            <div key={s.series} className="flex items-center gap-2 text-xs">
              <span className="w-28 flex-none truncate">{s.series}</span>
              <div className="grid flex-1 gap-px" style={{ gridTemplateColumns: `repeat(${times.length}, minmax(0, 1fr))` }}>
                {times.map((t) => {
                  const v = byTime.get(t)
                  return <span key={t} className="h-5 rounded-sm" style={{ background: v == null ? 'var(--line)' : heat(v) }}
                    title={`${s.series} ${new Date(t * 1000).toLocaleTimeString()}: ${v == null ? 'no data' : v.toFixed(1) + '%'}`} />
                })}
              </div>
            </div>
          )
        })}
      </div>
    </figure>
  )
}

// One hue, light to strong; the floor keeps idle cells visible.
const heat = (v: number) => `color-mix(in srgb, var(--s1) ${Math.round(14 + 0.86 * Math.min(100, v))}%, var(--panel))`

/** Ticks every second to show how fresh the page is. */
export function LiveBadge({ stamp }: { stamp: unknown }) {
  const [at, setAt] = useState(Date.now())
  const [now, setNow] = useState(Date.now())
  useEffect(() => { setAt(Date.now()); setNow(Date.now()) }, [stamp])
  useEffect(() => { const t = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(t) }, [])
  return (
    <span className="muted flex items-center gap-2 text-xs">
      <span aria-hidden className="pulse size-2 rounded-full" style={{ background: 'var(--good)' }} />
      updated {Math.round((now - at) / 1000)}s ago
    </span>
  )
}

/** Big solid number with its trend behind it. */
export function Tile({ label, value, color, points = [] }: { label: string; value: ReactNode; color: string; points?: number[] }) {
  const top = Math.max(...points, 0) * 1.1 || 1
  const line = points.map((v, i) => `${(100 * i) / (points.length - 1)},${40 - (26 * v) / top}`).join(' ')
  return (
    <div className="relative overflow-hidden rounded-md p-3 text-white" style={{ background: `linear-gradient(135deg, color-mix(in srgb, ${color} 72%, black), color-mix(in srgb, ${color} 45%, black))` }}>
      {points.length > 1 && (
        <svg viewBox="0 0 100 40" preserveAspectRatio="none" className="absolute inset-0 h-full w-full" aria-hidden>
          <polygon points={`0,40 ${line} 100,40`} fill="white" opacity="0.14" />
          <polyline points={line} fill="none" stroke="white" strokeOpacity="0.6" vectorEffect="non-scaling-stroke" />
        </svg>
      )}
      <div className="relative text-center">
        <div className="text-xs opacity-90">{label}</div>
        <div className="truncate text-3xl font-bold tabular-nums">{value}</div>
      </div>
    </div>
  )
}

/** Segmented "LCD" bar gauges: every server against CPU, memory and disk. */
export function BarGauges({ rows }: { rows: { label: string; href: string; values: [string, number | null][] }[] }) {
  return (
    <figure className="panel min-w-0 p-3">
      <figcaption className="mb-2 font-medium">Resource gauges</figcaption>
      <div className="max-h-72 space-y-3 overflow-auto">
        {rows.map((r) => (
          <div key={r.label} className="text-xs">
            <a href={r.href}>{r.label}</a>
            {r.values.map(([name, v]) => (
              <div key={name} className="mt-1 flex items-center gap-2">
                <span className="muted w-12 flex-none">{name}</span>
                <span aria-hidden className="flex h-3 flex-1 gap-0.5">
                  {Array.from({ length: 30 }, (_, i) => {
                    const at = (i * 100) / 30
                    const lit = v != null && v > at
                    return <span key={i} className="flex-1 rounded-[1px]" style={{ background: level(at), opacity: lit ? 1 : 0.14 }} />
                  })}
                </span>
                <strong className="w-12 flex-none text-right tabular-nums">{v == null ? '–' : v.toFixed(1) + '%'}</strong>
              </div>
            ))}
          </div>
        ))}
        {!rows.length && <p className="muted">No servers.</p>}
      </div>
    </figure>
  )
}

/** When each server was busy: the higher of CPU and memory per time step. */
export function Timeline({ data }: { data: Series[] }) {
  const use = data.filter((s) => s.metric === 'cpu.usage' || s.metric === 'memory.usage')
  const times = [...new Set(use.flatMap((s) => s.points.map((p) => p[0])))].sort((a, b) => a - b).slice(-90)
  const names = [...new Set(use.map((s) => s.series))].sort()
  const worst = new Map<string, number>()
  for (const s of use) for (const [t, v] of s.points) worst.set(`${s.series} ${t}`, Math.max(v, worst.get(`${s.series} ${t}`) ?? 0))
  return (
    <figure className="panel min-w-0 p-3">
      <figcaption className="mb-2 flex flex-wrap items-center gap-3 font-medium">
        <span className="mr-auto">Load timeline (CPU or memory)</span>
        {([['var(--good)', 'under 75%'], ['var(--warn)', '75% or more'], ['var(--crit)', '90% or more'], ['var(--line)', 'no data']] as const).map(([c, l]) => (
          <span key={l} className="muted flex items-center gap-1 text-xs font-normal"><span aria-hidden className="size-3 rounded-sm" style={{ background: c }} />{l}</span>
        ))}
      </figcaption>
      {!names.length && <p className="muted py-6 text-center">No data in this range.</p>}
      <div className="max-h-72 space-y-1 overflow-auto">
        {names.map((name) => (
          <div key={name} className="flex items-center gap-2 text-xs">
            <span className="w-28 flex-none truncate">{name}</span>
            <div className="flex h-5 flex-1 overflow-hidden rounded-sm">
              {times.map((t) => {
                const v = worst.get(`${name} ${t}`)
                return <span key={t} className="flex-1" style={{ background: v == null ? 'var(--line)' : level(v) }}
                  title={`${name} ${new Date(t * 1000).toLocaleTimeString()}: ${v == null ? 'no data' : v.toFixed(1) + '%'}`} />
              })}
            </div>
          </div>
        ))}
      </div>
    </figure>
  )
}

/** Columns mirrored around a baseline: received above, sent below, on one shared scale. */
export function Traffic({ data, format }: { data: Series[]; format: (v: number) => string }) {
  const rx = data.find((s) => s.metric === 'net.rx')?.points ?? []
  const tx = new Map((data.find((s) => s.metric === 'net.tx')?.points ?? []).map((p) => [p[0], p[1]]))
  const points = rx.slice(-80)
  const top = Math.max(...points.map((p) => p[1]), ...points.map((p) => tx.get(p[0]) ?? 0), 1)
  const width = 100 / Math.max(points.length, 1)
  return (
    <figure className="panel min-w-0 p-3">
      <figcaption className="mb-2 flex gap-3 font-medium">
        <span className="mr-auto">Total traffic</span>
        <span className="text-xs font-normal"><span aria-hidden style={{ color: 'var(--s1)' }}>▲</span> received</span>
        <span className="text-xs font-normal"><span aria-hidden style={{ color: 'var(--s2)' }}>▼</span> sent</span>
        <span className="muted text-xs font-normal">peak {format(top)}</span>
      </figcaption>
      {!points.length ? <p className="muted py-16 text-center">No data in this range.</p> : (
        <svg viewBox="0 0 100 60" preserveAspectRatio="none" className="h-52 w-full" role="img" aria-label="Received and sent traffic over time">
          <line x1="0" x2="100" y1="30" y2="30" stroke="var(--line)" vectorEffect="non-scaling-stroke" />
          {points.map(([t, v], i) => {
            const out = tx.get(t) ?? 0
            return (
              <g key={t}>
                <rect x={i * width} y={30 - (29 * v) / top} width={width * 0.75} height={(29 * v) / top} fill="var(--s1)" />
                <rect x={i * width} y={30} width={width * 0.75} height={(29 * out) / top} fill="var(--s2)" />
                <rect x={i * width} y="0" width={width} height="60" fill="transparent"><title>{`${new Date(t * 1000).toLocaleTimeString()}  in ${format(v)}  out ${format(out)}`}</title></rect>
              </g>
            )
          })}
        </svg>
      )}
    </figure>
  )
}

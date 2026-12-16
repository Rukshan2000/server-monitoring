import { useEffect, useRef, useState } from 'react'
import uPlot from 'uplot'
import { bytes, useData } from './lib'

export const ranges = ['5m', '15m', '1h', '6h', '24h', '7d', '30d']

export function RangePicker({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  return (
    <div className="flex gap-1" role="group" aria-label="Time range">
      {ranges.map((r) => <button key={r} aria-pressed={r === value} className={'btn' + (r === value ? ' btn-primary' : '')} onClick={() => onChange(r)}>{r}</button>)}
    </div>
  )
}

export type Series = { metric: string; series: string; points: [number, number, number][] }
export type Unit = 'percent' | 'bytes' | 'rate' | 'number' | 'ms'

const format: Record<Unit, (v: number) => string> = {
  percent: (v) => v.toFixed(1) + '%',
  bytes: (v) => bytes(v),
  rate: (v) => bytes(v, '/s'),
  number: (v) => String(Math.round(v * 100) / 100),
  ms: (v) => v.toFixed(0) + ' ms',
}

type Stats = { name: string; color: string; last: number | null; min: number; avg: number; max: number }

const height = (full: boolean) => (full ? Math.max(300, window.innerHeight - 320) : 220)

/**
 * One measure, one axis. Hover for values (the crosshair is shared between panels), drag to zoom,
 * double-click to reset, click a legend entry to isolate it.
 */
export function Chart({ title, data, unit, names, full = false, onExpand }: {
  title: string; data: Series[]; unit: Unit; names?: (s: Series) => string; full?: boolean; onExpand?: () => void
}) {
  const el = useRef<HTMLDivElement>(null)
  const tip = useRef<HTMLDivElement>(null)
  const plot = useRef<uPlot | null>(null)
  const zoomed = useRef(false)
  const only = useRef<string | null>(null)
  const [isolated, setIsolated] = useState<string | null>(null)
  const [theme, setTheme] = useState(0)
  only.current = isolated

  useEffect(() => {
    const bump = () => setTheme((t) => t + 1)
    addEventListener('themed', bump)
    return () => removeEventListener('themed', bump)
  }, [])

  const shown = data.slice(0, 8) // the palette has eight slots and never cycles
  const labels = shown.map((s) => (names ? names(s) : s.series || title))
  const times = [...new Set(shown.flatMap((s) => s.points.map((p) => p[0])))].sort((a, b) => a - b)
  const columns = shown.map((s) => {
    const byTime = new Map(s.points.map((p) => [p[0], p[1]]))
    return times.map((t) => byTime.get(t) ?? null)
  })
  const aligned = [times, ...columns] as uPlot.AlignedData
  const latest = useRef(aligned)
  latest.current = aligned
  const layout = labels.join('|') // the plot is rebuilt only when the set of series changes

  useEffect(() => {
    if (!el.current || !labels.length) return
    const css = getComputedStyle(document.documentElement)
    const color = (name: string) => css.getPropertyValue(name).trim()
    const axis = { stroke: color('--muted'), font: '11px system-ui', grid: { stroke: color('--line'), width: 1 }, ticks: { show: false } }
    const u = new uPlot({
      width: el.current.clientWidth,
      height: height(full),
      legend: { show: false },
      cursor: { sync: { key: 'panels' }, points: { size: 8 } },
      scales: { y: { range: (_, min, max) => [Math.min(0, min ?? 0), unit === 'percent' ? Math.min(100, Math.max(10, (max || 0) * 1.25)) : (max || 1) * 1.15] } },
      axes: [axis, { ...axis, size: 68, values: (_, ticks) => ticks.map(format[unit]) }],
      series: [{}, ...labels.map((label, i) => {
        const stroke = color(`--s${i + 1}`)
        return {
          label, stroke, width: 1.5, points: { show: latest.current[0].length < 2 },
          show: only.current === null || only.current === label,
          fill: (self: uPlot) => {
            const g = self.ctx.createLinearGradient(0, self.bbox.top, 0, self.bbox.top + self.bbox.height)
            g.addColorStop(0, stroke + '40')
            g.addColorStop(1, stroke + '05')
            return g
          },
        }
      })],
      hooks: {
        setSelect: [(self) => { if (self.select.width > 0) zoomed.current = true }],
        setCursor: [(self) => {
          const box = tip.current
          if (!box) return
          const { idx, left = -1, top = -1 } = self.cursor
          // Only the panel under the mouse shows a tooltip; the others just follow the crosshair.
          if (idx == null || left < 0 || !self.root.matches(':hover')) { box.hidden = true; return }
          const rows = self.series.slice(1)
            .map((s, i) => ({ label: String(s.label), color: color(`--s${i + 1}`), v: self.data[i + 1][idx], show: s.show }))
            .filter((r) => r.show && r.v != null)
            .sort((a, b) => b.v! - a.v!)
          const stamp = document.createElement('div')
          stamp.className = 'muted'
          stamp.textContent = new Date(self.data[0][idx] * 1000).toLocaleString()
          // Built with textContent: series names come from monitored hosts.
          box.replaceChildren(stamp, ...rows.map((r) => {
            const line = document.createElement('div')
            line.className = 'flex items-center gap-2'
            const key = document.createElement('span')
            key.className = 'inline-block h-0.5 w-3'
            key.style.background = r.color
            const name = document.createElement('span')
            name.className = 'mr-auto'
            name.textContent = r.label
            const value = document.createElement('strong')
            value.textContent = format[unit](r.v!)
            line.append(key, name, value)
            return line
          }))
          box.hidden = false
          const wide = self.over.clientWidth
          box.style.left = `${self.over.offsetLeft + (left > wide / 2 ? left - box.offsetWidth - 12 : left + 12)}px`
          box.style.top = `${self.over.offsetTop + Math.min(top, Math.max(0, self.over.clientHeight - box.offsetHeight))}px`
        }],
      },
    }, latest.current, el.current)
    plot.current = u
    zoomed.current = false
    u.over.addEventListener('dblclick', () => { zoomed.current = false; u.setData(latest.current) })
    u.over.addEventListener('mouseleave', () => { if (tip.current) tip.current.hidden = true })
    const resize = new ResizeObserver(() => el.current && u.setSize({ width: el.current.clientWidth, height: height(full) }))
    resize.observe(el.current)
    return () => { resize.disconnect(); u.destroy(); plot.current = null }
  }, [layout, unit, theme, full])

  // Live updates replace the data in place, keeping any zoom.
  useEffect(() => { plot.current?.setData(latest.current, !zoomed.current); if (zoomed.current) plot.current?.redraw() }, [data])

  useEffect(() => {
    labels.forEach((label, i) => plot.current?.setSeries(i + 1, { show: isolated === null || isolated === label }))
  }, [isolated, layout])

  const stats: Stats[] = columns.map((column, i) => {
    const values = column.filter((v): v is number => v != null)
    return {
      name: labels[i], color: `var(--s${i + 1})`, last: values.at(-1) ?? null,
      min: Math.min(...values), max: Math.max(...values), avg: values.reduce((a, b) => a + b, 0) / values.length,
    }
  })
  const show = (v: number | null) => (v == null || !Number.isFinite(v) ? '–' : format[unit](v))

  return (
    <figure className="panel min-w-0 p-3">
      <figcaption className="mb-2 flex items-center">
        <span className="mr-auto font-medium">{title}</span>
        {onExpand && shown.length > 0 && <button className="muted cursor-pointer px-1" aria-label={`Expand ${title}`} title="Full screen" onClick={onExpand}>⤢</button>}
      </figcaption>
      {shown.length ? (
        <>
          <div className="relative">
            <div ref={el} />
            <div ref={tip} hidden className="panel pointer-events-none absolute z-10 min-w-40 p-2 text-xs shadow-lg" />
          </div>
          <div className="mt-1 max-h-32 overflow-auto">
            <table className="legend text-xs">
              <thead><tr><th>Series</th><th>Last</th><th>Min</th><th>Avg</th><th>Max</th></tr></thead>
              <tbody>
                {stats.map((s) => (
                  <tr key={s.name} style={{ opacity: isolated && isolated !== s.name ? 0.4 : 1 }}>
                    <td>
                      <button className="flex cursor-pointer items-center gap-2" aria-pressed={isolated === s.name} onClick={() => setIsolated(isolated === s.name ? null : s.name)}>
                        <span className="inline-block h-0.5 w-3" style={{ background: s.color }} />{s.name}
                      </button>
                    </td>
                    <td>{show(s.last)}</td><td>{show(s.min)}</td><td>{show(s.avg)}</td><td>{show(s.max)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      ) : <p className="muted py-16 text-center">No data in this range.</p>}
      {data.length > 8 && <p className="muted text-xs">Showing 8 of {data.length} series.</p>}
    </figure>
  )
}

/** Arc gauge for a percentage. The number is always shown, so colour is never the only signal. */
export function Gauge({ label, value }: { label: string; value: number | null | undefined }) {
  const v = Math.min(100, Math.max(0, value ?? 0))
  const color = v >= 90 ? 'var(--crit)' : v >= 75 ? 'var(--warn)' : 'var(--good)'
  const arc = 'M 10 60 A 50 50 0 0 1 110 60'
  return (
    <div className="panel p-3 text-center">
      <div className="muted text-xs">{label}</div>
      <svg viewBox="0 0 120 68" className="mx-auto w-full max-w-44" role="img" aria-label={`${label}: ${value == null ? 'no data' : v.toFixed(1) + '%'}`}>
        <path d={arc} fill="none" stroke="var(--line)" strokeWidth="11" />
        {value != null && <path d={arc} fill="none" stroke={color} strokeWidth="11" pathLength={100} strokeDasharray={`${v} 100`} />}
        <text x="60" y="60" textAnchor="middle" fontSize="19" fontWeight="600" fill="currentColor">{value == null ? '–' : v.toFixed(1) + '%'}</text>
      </svg>
    </div>
  )
}

/** Fetches history once and draws one chart per [title, metrics, unit]. */
export function History({ path, range, charts }: { path: string; range: string; charts: [string, string[], Unit][] }) {
  const metrics = charts.flatMap((c) => c[1]).join(',')
  const { data, error } = useData<Series[]>(`${path}?range=${range}&metric=${metrics}`)
  const [expanded, setExpanded] = useState<string | null>(null)
  useEffect(() => {
    if (!expanded) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setExpanded(null) }
    addEventListener('keydown', onKey)
    return () => removeEventListener('keydown', onKey)
  }, [expanded])
  if (error) return <p role="alert" className="panel p-4">{error}</p>

  const chart = ([title, wanted, unit]: [string, string[], Unit], full: boolean) => (
    <Chart key={`${title} ${range}`} title={title} unit={unit} full={full} onExpand={full ? undefined : () => setExpanded(title)}
      data={(data ?? []).filter((s) => wanted.includes(s.metric)).sort((a, b) => wanted.indexOf(a.metric) - wanted.indexOf(b.metric) || a.series.localeCompare(b.series))}
      names={(s) => [wanted.length > 1 ? s.metric.split('.')[1] : '', s.series].filter(Boolean).join(' ') || title} />
  )
  const big = charts.find((c) => c[0] === expanded)

  return (
    <>
      <div className="grid gap-3 lg:grid-cols-2">{charts.map((c) => chart(c, false))}</div>
      {big && (
        <div className="fixed inset-0 z-20 overflow-y-auto p-4" style={{ background: 'var(--bg)' }} role="dialog" aria-modal="true" aria-label={big[0]}>
          <div className="mb-2 flex items-center">
            <span className="muted mr-auto text-xs">Range {range}. Drag to zoom, double-click to reset.</span>
            <button className="btn" autoFocus onClick={() => setExpanded(null)}>Close</button>
          </div>
          {chart(big, true)}
        </div>
      )}
    </>
  )
}

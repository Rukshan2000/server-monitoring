import { useEffect, useRef, useState } from 'react'
import uPlot from 'uplot'
import { bytes, useData } from './lib'

export const ranges = ['15m', '1h', '6h', '24h', '7d', '30d']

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

/** One measure, one axis. Colours follow the series name order, so they stay put across refreshes. */
export function Chart({ title, data, unit, names }: { title: string; data: Series[]; unit: Unit; names?: (s: Series) => string }) {
  const el = useRef<HTMLDivElement>(null)
  const [theme, setTheme] = useState(0)
  useEffect(() => {
    const bump = () => setTheme((t) => t + 1)
    addEventListener('themed', bump)
    return () => removeEventListener('themed', bump)
  }, [])

  const shown = data.slice(0, 8) // the palette has eight slots and never cycles

  useEffect(() => {
    if (!el.current || !shown.length) return
    const css = getComputedStyle(document.documentElement)
    const color = (name: string) => css.getPropertyValue(name).trim()
    const times = [...new Set(shown.flatMap((s) => s.points.map((p) => p[0])))].sort((a, b) => a - b)
    const columns = shown.map((s) => {
      const byTime = new Map(s.points.map((p) => [p[0], p[1]]))
      return times.map((t) => byTime.get(t) ?? null)
    })
    const axis = { stroke: color('--muted'), grid: { stroke: color('--line'), width: 1 }, ticks: { show: false } }
    const plot = new uPlot({
      width: el.current.clientWidth,
      height: 200,
      scales: { y: { range: (_, min, max) => [Math.min(0, min ?? 0), unit === 'percent' ? 100 : (max || 1) * 1.1] } },
      axes: [axis, { ...axis, size: 70, values: (_, ticks) => ticks.map(format[unit]) }],
      series: [{}, ...shown.map((s, i) => ({
        label: names ? names(s) : s.series || title,
        stroke: color(`--s${i + 1}`),
        width: 2,
        points: { show: times.length < 2 },
        value: (_: uPlot, v: number | null) => (v == null ? '–' : format[unit](v)),
      }))],
    }, [times, ...columns], el.current)
    const resize = new ResizeObserver(() => el.current && plot.setSize({ width: el.current.clientWidth, height: 200 }))
    resize.observe(el.current)
    return () => { resize.disconnect(); plot.destroy() }
  }, [data, unit, title, theme])

  return (
    <figure className="panel min-w-0 p-3">
      <figcaption className="mb-2 font-medium">{title}</figcaption>
      {shown.length ? <div ref={el} /> : <p className="muted py-16 text-center">No data in this range.</p>}
      {data.length > 8 && <p className="muted text-xs">Showing 8 of {data.length} series.</p>}
    </figure>
  )
}

/** Fetches history once and draws one chart per [title, metrics, unit]. */
export function History({ path, range, charts }: { path: string; range: string; charts: [string, string[], Unit][] }) {
  const metrics = charts.flatMap((c) => c[1]).join(',')
  const { data, error } = useData<Series[]>(`${path}?range=${range}&metric=${metrics}`)
  if (error) return <p role="alert" className="panel p-4">{error}</p>
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      {charts.map(([title, wanted, unit]) => (
        <Chart key={title} title={title} unit={unit}
          data={(data ?? []).filter((s) => wanted.includes(s.metric)).sort((a, b) => wanted.indexOf(a.metric) - wanted.indexOf(b.metric) || a.series.localeCompare(b.series))}
          names={(s) => [wanted.length > 1 ? s.metric.split('.')[1] : '', s.series].filter(Boolean).join(' ') || title} />
      ))}
    </div>
  )
}

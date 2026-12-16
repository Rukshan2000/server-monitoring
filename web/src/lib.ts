import { useCallback, useEffect, useRef, useState } from 'react'

export type Row = Record<string, any>
export type Me = { id: number; email: string; role: string; permissions: string[] }

export async function api<T = any>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const res = await fetch('/api' + path, {
    method,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (res.status === 401 && path !== '/login') dispatchEvent(new Event('signed-out'))
  const text = await res.text()
  const data = text ? JSON.parse(text) : null
  if (!res.ok) throw new Error(data?.error ?? res.statusText)
  return data as T
}

/** Loads a GET endpoint and reloads it after live events, at most once every few seconds. */
export function useData<T = any>(path: string | null, live = true) {
  const [data, setData] = useState<T>()
  const [error, setError] = useState('')
  const current = useRef(path)
  current.current = path

  const reload = useCallback(() => {
    if (!path) return
    api<T>(path).then(
      (d) => { if (current.current === path) { setData(d); setError('') } },
      (e: Error) => { if (current.current === path) setError(e.message) },
    )
  }, [path])

  useEffect(() => {
    setData(undefined)
    reload()
    if (!live) return
    let timer: number | undefined
    const onLive = () => { timer ??= window.setTimeout(() => { timer = undefined; reload() }, 1500) }
    const slow = window.setInterval(reload, 60000) // in case events are missed
    addEventListener('live', onLive)
    return () => { removeEventListener('live', onLive); clearTimeout(timer); clearInterval(slow) }
  }, [reload, live])

  return { data, error, reload }
}

export const pct = (v: number | null | undefined) => (v == null ? '–' : v.toFixed(1) + '%')

export function bytes(v: number | null | undefined, suffix = '') {
  if (v == null) return '–'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let i = 0
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++ }
  return `${v.toFixed(i && v < 100 ? 1 : 0)} ${units[i]}${suffix}`
}

export function duration(seconds: number | null | undefined) {
  if (seconds == null) return '–'
  const d = Math.floor(seconds / 86400), h = Math.floor((seconds % 86400) / 3600), m = Math.floor((seconds % 3600) / 60)
  return d ? `${d}d ${h}h` : h ? `${h}h ${m}m` : `${m}m`
}

export const when = (v: string | null | undefined) => (v ? new Date(v).toLocaleString() : '–')

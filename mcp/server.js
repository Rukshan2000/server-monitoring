#!/usr/bin/env node
// MCP server for the monitoring platform: lets Claude see what is wrong and act on it.
// Runs over stdio (Claude Code starts it), or over HTTP when PORT is set (needs MCP_TOKEN; clients send it as a Bearer token).
// Env: MONITOR_URL (e.g. http://156.67.27.148:8082) and MONITOR_TOKEN (an API key from the dashboard's Users page),
// or MONITOR_EMAIL + MONITOR_PASSWORD to sign in instead.
// Use an operator account for the write tools, or a viewer account to keep everything read-only.
import { McpServer } from '@modelcontextprotocol/sdk/server/mcp.js'
import { StdioServerTransport } from '@modelcontextprotocol/sdk/server/stdio.js'
import { z } from 'zod'
import http from 'node:http'
import crypto from 'node:crypto'
import { StreamableHTTPServerTransport } from '@modelcontextprotocol/sdk/server/streamableHttp.js'

const { MONITOR_URL, MONITOR_TOKEN, MONITOR_EMAIL, MONITOR_PASSWORD } = process.env
if (!MONITOR_URL || !(MONITOR_TOKEN || (MONITOR_EMAIL && MONITOR_PASSWORD))) {
  console.error('Set MONITOR_URL and MONITOR_TOKEN (or MONITOR_EMAIL and MONITOR_PASSWORD)')
  process.exit(1)
}
const base = MONITOR_URL.replace(/\/+$/, '')

let cookie = ''
const auth = () => (MONITOR_TOKEN ? { Authorization: 'Bearer ' + MONITOR_TOKEN } : { Cookie: cookie })
async function login() {
  if (MONITOR_TOKEN) return
  const res = await fetch(base + '/api/login', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email: MONITOR_EMAIL, password: MONITOR_PASSWORD }),
  })
  if (!res.ok) throw new Error(`login failed (${res.status}): check MONITOR_EMAIL / MONITOR_PASSWORD`)
  cookie = res.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ')
}

/** Calls the dashboard API, logging in first and again when the session has expired. */
async function api(method, path, body) {
  for (let attempt = 0; attempt < 2; attempt++) {
    if (!MONITOR_TOKEN && !cookie) await login()
    const res = await fetch(base + '/api' + path, {
      method, headers: { 'Content-Type': 'application/json', ...auth() },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    if (res.status === 401 && attempt === 0 && !MONITOR_TOKEN) { cookie = ''; continue }
    const text = await res.text()
    if (!res.ok) throw new Error(`${method} ${path} -> ${res.status}: ${text.slice(0, 300)}`)
    return text ? JSON.parse(text) : null
  }
}

const out = (v) => ({ content: [{ type: 'text', text: typeof v === 'string' ? v : JSON.stringify(v, null, 1) }] })
const run = (fn) => async (args) => {
  try { return out(await fn(args)) } catch (e) { return { isError: true, content: [{ type: 'text', text: String(e.message) }] } }
}

function build() {
const server = new McpServer({ name: 'server-monitoring', version: '1.0.0' })

server.registerTool('diagnose', {
  description: 'START HERE. One-call summary of what is wrong right now: servers that are not online or critical, open alerts, endpoints that are down, failed services. Each problem comes with a suggested next step.',
  inputSchema: {},
}, run(async () => {
  const [overview, servers, alerts, endpoints, services] = await Promise.all([
    api('GET', '/overview'), api('GET', '/servers'), api('GET', '/alerts'), api('GET', '/endpoints'), api('GET', '/services'),
  ])
  const problems = []
  for (const s of servers.items ?? servers) {
    if (s.status && s.status !== 'online') problems.push({ type: 'server', id: s.id, name: s.name, status: s.status, next: 'get_server for detail; if offline check the monitor-agent service on the host (systemctl status monitor-agent)' })
  }
  const upNow = new Set(endpoints.filter((e) => e.up).map((e) => e.name))
  for (const a of alerts.filter((a) => !a.resolved_at)) {
    const stale = upNow.has(a.series) // the endpoint it is about is passing again
    problems.push({ type: 'alert', id: a.id, severity: a.severity, summary: a.summary, since: a.started_at, acknowledged: !!a.acknowledged_at,
      ...(stale && { possibly_stale: `endpoint "${a.series}" is up now, so this alert should have resolved; check the alert rule / engine` }),
      next: stale ? 'Check why it did not resolve (list_endpoints shows it up)' : 'Fix the cause, then the alert resolves itself; acknowledge_alert if someone is on it' })
  }
  for (const e of endpoints.filter((e) => !e.up && e.enabled && !e.known_down)) {
    problems.push({ type: 'endpoint', id: e.id, name: e.name, target: e.target, status_code: e.status_code, error: e.error, next: 'endpoint_history; 404/401 usually means the check needs a health path (update the target); 502 means the upstream app is down; timeouts mean the service is hung' })
  }
  for (const s of services.filter((s) => s.active_state && s.active_state !== 'active')) {
    problems.push({ type: 'service', id: s.id, server: s.server, unit: s.unit, state: `${s.active_state}/${s.sub_state}`, next: 'systemctl status / journalctl -u <unit> on the host, then restart' })
  }
  return { fleet: overview, problem_count: problems.length, problems }
}))

server.registerTool('list_servers', { description: 'All monitored servers with status, CPU, memory and disk.', inputSchema: {} }, run(() => api('GET', '/servers')))

server.registerTool('get_server', {
  description: 'One server in detail, including its health report (firewall, SSH, updates, open ports, databases).',
  inputSchema: { id: z.number().int() },
}, run(async ({ id }) => ({ server: await api('GET', `/servers/${id}`), fleet_health: (await api('GET', '/health')) })))

server.registerTool('list_alerts', {
  description: 'Alerts, newest first. state: open (default), resolved or all.',
  inputSchema: { state: z.enum(['open', 'resolved', 'all']).default('open') },
}, run(async ({ state }) => (await api('GET', '/alerts')).filter((a) => state === 'all' || (state === 'open') === !a.resolved_at)))

server.registerTool('list_endpoints', {
  description: 'Endpoint checks (HTTP and TCP) with their latest result. only_down limits to failing ones.',
  inputSchema: { only_down: z.boolean().default(false) },
}, run(async ({ only_down }) => (await api('GET', '/endpoints')).filter((e) => !only_down || !e.up)))

server.registerTool('endpoint_history', {
  description: 'Recent check results for one endpoint: when it failed, status codes, response times, errors.',
  inputSchema: { id: z.number().int() },
}, run(({ id }) => api('GET', `/endpoints/${id}/history`)))

server.registerTool('recent_events', { description: 'Recent activity feed (alerts firing and resolving, logins).', inputSchema: {} }, run(() => api('GET', '/events')))
server.registerTool('whatsapp_status', { description: 'Whether the WhatsApp bot number is linked (needs admin).', inputSchema: {} }, run(() => api('GET', '/whatsapp')))

// Write tools (operator or admin account).
server.registerTool('acknowledge_alert', {
  description: 'Mark an alert as acknowledged (someone is working on it). Needs an operator account.',
  inputSchema: { id: z.number().int() },
}, run(async ({ id }) => { await api('POST', `/alerts/${id}/acknowledge`); return `alert ${id} acknowledged` }))

server.registerTool('set_endpoint_known_down', {
  description: 'Mute (true) or unmute (false) an endpoint that is down on purpose: no alerts and no effect on server status. Needs an operator account.',
  inputSchema: { id: z.number().int(), known_down: z.boolean() },
}, run(async ({ id, known_down }) => { await api('PUT', `/endpoints/${id}/known-down`, { known_down }); return `endpoint ${id} known_down=${known_down}` }))

server.registerTool('update_endpoint_target', {
  description: 'Change the URL or host:port an endpoint check uses, e.g. to point it at a /health path. Needs an operator account.',
  inputSchema: { id: z.number().int(), target: z.string() },
}, run(async ({ id, target }) => {
  const e = (await api('GET', '/endpoints')).find((e) => e.id === id)
  if (!e) throw new Error(`endpoint ${id} not found`)
  await api('PUT', `/endpoints/${id}`, { server_id: e.server_id, name: e.name, kind: e.kind, target, interval_seconds: e.interval_seconds, timeout_ms: e.timeout_ms, enabled: e.enabled })
  return `endpoint ${id} (${e.name}) now checks ${target}`
}))

server.registerTool('add_endpoint', {
  description: 'Add an HTTP(S) URL or TCP host:port check. Needs an operator account.',
  inputSchema: {
    name: z.string(), kind: z.enum(['http', 'tcp']), target: z.string(),
    server_id: z.number().int().optional(), interval_seconds: z.number().int().default(60), timeout_ms: z.number().int().default(5000),
  },
}, run(async (a) => { await api('POST', '/endpoints', { enabled: true, server_id: a.server_id ?? null, ...a }); return `added ${a.name}` }))

server.registerPrompt('triage', {
  description: 'Find what is wrong with the servers and fix it',
}, () => ({
  messages: [{ role: 'user', content: { type: 'text', text:
    'Call diagnose. For each problem find the root cause (endpoint_history, get_server, and SSH to the host if you have access), ' +
    'fix what is safe to fix, and tell me what you changed. Ask before restarting production services or editing nginx. ' +
    'Do not mute or delete a check just to make it green unless I say it is down on purpose.' } }],
}))

return server
}

if (!process.env.PORT) {
  await build().connect(new StdioServerTransport())
} else {
  const TOKEN = process.env.MCP_TOKEN
  if (!TOKEN) { console.error('MCP_TOKEN is required when PORT is set'); process.exit(1) }
  const authorized = (req) => {
    const a = Buffer.from(req.headers.authorization || ''), b = Buffer.from('Bearer ' + TOKEN)
    return a.length === b.length && crypto.timingSafeEqual(a, b)
  }
  const reply = (res, code, obj) => { res.writeHead(code, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(obj)) }
  http.createServer(async (req, res) => {
    try {
      if (req.url === '/healthz') return reply(res, 200, { ok: true })
      if (!authorized(req)) return reply(res, 401, { error: 'unauthorized' })
      if (req.url !== '/mcp') return reply(res, 404, { error: 'not found' })
      if (req.method !== 'POST') return reply(res, 405, { error: 'use POST' })
      let n = 0; const chunks = []
      for await (const c of req) { n += c.length; if (n > 1 << 20) return reply(res, 413, { error: 'too large' }); chunks.push(c) }
      // Stateless: a fresh server per request, so nothing is kept between calls.
      const server = build(), transport = new StreamableHTTPServerTransport({ sessionIdGenerator: undefined })
      res.on('close', () => { transport.close(); server.close() })
      await server.connect(transport)
      await transport.handleRequest(req, res, JSON.parse(Buffer.concat(chunks)))
    } catch (e) {
      console.error('request failed', e.message)
      if (!res.headersSent) reply(res, 500, { error: 'request failed' })
    }
  }).listen(Number(process.env.PORT), '0.0.0.0')
}

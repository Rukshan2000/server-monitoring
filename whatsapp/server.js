// whatsapp-web.js sidecar: links one WhatsApp number (the bot) and sends messages for the monitoring server.
//   GET  /status -> {state, qr, number}   state: starting | qr | authenticating | ready | disconnected
//   POST /send   {to, text}
// Every request needs "Authorization: Bearer $WHATSAPP_TOKEN". Not published outside the compose network.
const http = require('http')
const crypto = require('crypto')
const fs = require('fs')
const path = require('path')
const QR = require('qrcode')
const { Client, LocalAuth } = require('whatsapp-web.js')

const TOKEN = process.env.WHATSAPP_TOKEN
if (!TOKEN) { console.error('WHATSAPP_TOKEN is required'); process.exit(1) }

const WA_VERSION = process.env.WA_VERSION || '2.3000.1059513149'
let state = 'starting', qr = null, number = null, client

// A recreated container has a new hostname, so Chromium refuses the old profile lock. Nothing else uses /data.
function clearLocks(dir) {
  for (const e of fs.existsSync(dir) ? fs.readdirSync(dir, { withFileTypes: true }) : []) {
    const p = path.join(dir, e.name)
    if (e.isDirectory()) clearLocks(p)
    else if (/^Singleton(Lock|Cookie|Socket)$/.test(e.name)) fs.rmSync(p, { force: true })
    else if (e.isSymbolicLink() && e.name.startsWith('Singleton')) fs.rmSync(p, { force: true })
  }
}

function start() {
  clearLocks('/data')
  state = 'starting'; qr = null
  client = new Client({
    authStrategy: new LocalAuth({ dataPath: '/data' }),
    // The newest WhatsApp Web build (2.3000.1059530740) breaks whatsapp-web.js ("ready" never fires), so pin a
    // build that works. Change WA_VERSION when a newer whatsapp-web.js release supports the latest one.
    webVersion: WA_VERSION,
    webVersionCache: { type: 'remote', remotePath: `https://raw.githubusercontent.com/wppconnect-team/wa-version/main/html/${WA_VERSION}-alpha.html` },
    authTimeoutMs: 180000,
    // Headless Chromium's default user agent makes WhatsApp Web refuse to load ("works with Chrome 100+").
    userAgent: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/137.0.0.0 Safari/537.36',
    puppeteer: { headless: true, protocolTimeout: 180000, executablePath: process.env.CHROMIUM_PATH || '/usr/bin/chromium', args: ['--no-sandbox', '--disable-setuid-sandbox', '--disable-dev-shm-usage'] },
  })
  client.on('qr', async (q) => { state = 'qr'; qr = await QR.toDataURL(q, { margin: 1, width: 300 }) })
  client.on('authenticated', () => { console.log('authenticated'); state = 'authenticating'; qr = null })
  client.on('loading_screen', (pct, msg) => console.log('loading', pct, msg))
  client.on('change_state', (st) => console.log('state', st))
  client.on('ready', () => { state = 'ready'; qr = null; number = client.info.wid.user; console.log('ready as', number) })
  client.on('auth_failure', (m) => { console.error('auth failure', m); state = 'disconnected' })
  client.on('disconnected', (why) => {
    console.error('disconnected', why); state = 'disconnected'; number = null
    client.destroy().catch(() => {}).finally(() => setTimeout(start, 5000))
  })
  client.initialize().catch((e) => {
    console.error('init failed', e.message); state = 'disconnected'
    client.destroy().catch(() => {}).finally(() => setTimeout(start, 15000)) // destroy, or every retry leaks a Chromium
  })
}
start()

const authorized = (req) => {
  const a = Buffer.from(req.headers.authorization || ''), b = Buffer.from('Bearer ' + TOKEN)
  return a.length === b.length && crypto.timingSafeEqual(a, b)
}
const reply = (res, code, obj) => { res.writeHead(code, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(obj)) }
const readJSON = (req) => new Promise((ok, no) => {
  let n = 0; const chunks = []
  req.on('data', (c) => { n += c.length; if (n > 64 * 1024) { no(new Error('too large')); req.destroy() } else chunks.push(c) })
  req.on('end', () => { try { ok(JSON.parse(Buffer.concat(chunks))) } catch (e) { no(e) } })
})

http.createServer(async (req, res) => {
  if (!authorized(req)) return reply(res, 401, { error: 'unauthorized' })
  try {
    if (req.method === 'GET' && req.url === '/status') return reply(res, 200, { state, qr, number })
    if (req.method === 'POST' && req.url === '/send') {
      const { to, text } = await readJSON(req)
      const digits = String(to || '').replace(/\D/g, '')
      if (digits.length < 8 || digits.length > 15 || !text) return reply(res, 400, { error: 'to and text are required' })
      if (state !== 'ready') return reply(res, 503, { error: `WhatsApp is not linked (state: ${state}); scan the QR code in the dashboard` })
      const id = await client.getNumberId(digits)
      if (!id) return reply(res, 404, { error: 'number is not on WhatsApp' })
      await client.sendMessage(id._serialized, String(text).slice(0, 4000))
      return reply(res, 200, { ok: true })
    }
    reply(res, 404, { error: 'not found' })
  } catch (e) {
    console.error('request failed', e.message)
    reply(res, 500, { error: 'request failed' })
  }
}).listen(3000, '0.0.0.0')

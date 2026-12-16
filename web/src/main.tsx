import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { api, Me } from './lib'
import { Audit, Settings, Users } from './pages/admin'
import { Control } from './pages/control'
import { Alerts, Channels, Rules } from './pages/alerts'
import { ServerDetail } from './pages/detail'
import { Health } from './pages/health'
import { Endpoints, Services } from './pages/monitors'
import { Overview } from './pages/overview'
import { Agents, Groups, Servers } from './pages/servers'
import './styles.css'
import { Form, Modal } from './ui'

function setTheme(dark: boolean) {
  document.documentElement.classList.toggle('dark', dark)
  localStorage.setItem('theme', dark ? 'dark' : 'light')
  dispatchEvent(new Event('themed'))
}
setTheme(localStorage.getItem('theme') ? localStorage.getItem('theme') === 'dark' : matchMedia('(prefers-color-scheme: dark)').matches)

const nav: [path: string, label: string, permission?: string][] = [
  ['', 'Overview'], ['servers', 'Servers'], ['health', 'Health & security'], ['control', 'Control', 'monitoring.write'], ['alerts', 'Alert center'], ['rules', 'Alert rules'], ['channels', 'Notifications', 'settings.manage'],
  ['services', 'Services'], ['endpoints', 'Endpoints'], ['groups', 'Groups'], ['agents', 'Agents'], ['settings', 'Settings'],
  ['users', 'Users', 'users.manage'], ['audit', 'Audit log', 'audit.read'],
]

function App() {
  const [me, setMe] = useState<Me | null>()
  const [route, setRoute] = useState(location.hash.slice(2))
  const [menu, setMenu] = useState(false)
  const [password, setPassword] = useState(false)
  const [live, setLive] = useState(true)
  const load = () => api<Me>('/me').then(setMe, () => setMe(null))

  useEffect(() => {
    load()
    const onHash = () => { setRoute(location.hash.slice(2)); setMenu(false) }
    const onOut = () => setMe(null)
    addEventListener('hashchange', onHash)
    addEventListener('signed-out', onOut)
    return () => { removeEventListener('hashchange', onHash); removeEventListener('signed-out', onOut) }
  }, [])

  useEffect(() => {
    if (!me) return
    const events = new EventSource('/api/events') // reconnects by itself
    events.onmessage = () => dispatchEvent(new Event('live'))
    events.onopen = () => { setLive(true); dispatchEvent(new Event('live')) }
    events.onerror = () => setLive(false)
    return () => events.close()
  }, [me])

  if (me === undefined) return null
  if (!me) {
    return (
      <main className="mx-auto mt-24 max-w-sm p-4">
        <div className="panel p-5">
          <h1 className="mb-4 text-lg font-semibold">Server Monitor</h1>
          <Form label="Sign in" fields={[{ name: 'email', label: 'Email', type: 'email' }, { name: 'password', label: 'Password', type: 'password' }]}
            submit={async (v) => { await api('/login', 'POST', v); await load() }} />
        </div>
      </main>
    )
  }

  const can = (p: string) => me.permissions.includes(p)
  const canWrite = can('monitoring.write')
  const [section, id] = route.split('/')
  const pages: Record<string, React.ReactNode> = {
    '': <Overview />, health: <Health />, control: <Control />,
    servers: id ? <ServerDetail key={id} id={id} canWrite={canWrite} /> : <Servers canWrite={canWrite} />,
    alerts: <Alerts canWrite={canWrite} />, rules: <Rules canWrite={canWrite} />, channels: <Channels />,
    services: <Services canWrite={canWrite} />, endpoints: <Endpoints canWrite={canWrite} />, groups: <Groups canWrite={canWrite} />,
    agents: <Agents canWrite={canWrite} />, settings: <Settings me={me} />, users: <Users me={me} />, audit: <Audit />,
  }

  return (
    <div className="md:flex md:min-h-screen">
      <aside className="panel flex-none !rounded-none p-3 md:w-48">
        <div className="flex items-center gap-2">
          <strong className="mr-auto">Server Monitor</strong>
          <button className="btn md:hidden" aria-expanded={menu} onClick={() => setMenu(!menu)}>Menu</button>
        </div>
        <nav className={(menu ? 'block' : 'hidden') + ' mt-3 md:block'}>
          {nav.filter(([, , p]) => !p || can(p)).map(([path, label]) => (
            <a key={path} href={`#/${path}`} aria-current={section === path ? 'page' : undefined}
              className={'block rounded px-2 py-1 !no-underline ' + (section === path ? 'font-semibold' : '!text-(--ink)')}>{label}</a>
          ))}
          <div className="mt-4 space-y-2">
            <p className="muted break-all text-xs">{me.email} ({me.role})</p>
            <p className="muted text-xs" role="status">{live ? '● Live' : '○ Reconnecting…'}</p>
            <button className="btn w-full" onClick={() => setTheme(!document.documentElement.classList.contains('dark'))}>Light / dark</button>
            <button className="btn w-full" onClick={() => setPassword(true)}>Change password</button>
            <button className="btn w-full" onClick={async () => { await api('/logout', 'POST'); setMe(null) }}>Sign out</button>
          </div>
        </nav>
      </aside>
      <main className="min-w-0 flex-1 p-4">{pages[section] ?? <p>Page not found.</p>}</main>
      {password && (
        <Modal title="Change password" onClose={() => setPassword(false)}>
          <Form fields={[{ name: 'current', label: 'Current password', type: 'password' }, { name: 'new', label: 'New password (12+ characters)', type: 'password' }]}
            submit={async (v) => { await api('/me/password', 'POST', v); setPassword(false); setMe(null) }} />
        </Modal>
      )}
    </div>
  )
}

createRoot(document.getElementById('root')!).render(<App />)

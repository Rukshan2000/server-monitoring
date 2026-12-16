import { useState } from 'react'
import { Row, useData } from '../lib'
import { Page } from '../ui'

// The dashboard never runs anything: it only copies commands for you to run over SSH.
// Names go into a shell command, so only characters with no meaning to a shell are accepted.
const safeName = /^[A-Za-z0-9_][A-Za-z0-9_.@:-]*$/
const safeTarget = /^([a-z_][a-z0-9_-]*@)?[A-Za-z0-9[\]][A-Za-z0-9.:[\]-]*$/i

type Command = [label: string, command: string, danger?: string]

const apps: Record<string, (n: string) => Command[]> = {
  'Docker container': (n) => [
    ['Start (up)', `docker start ${n}`], ['Stop (down)', `docker stop ${n}`, `This takes ${n} offline.`], ['Restart', `docker restart ${n}`],
    ['Status', `docker ps -a --filter name=${n}`], ['Last logs', `docker logs --tail 100 ${n}`], ['Usage', `docker stats --no-stream ${n}`],
  ],
  'System service': (n) => [
    ['Start (up)', `systemctl start ${n}`], ['Stop (down)', `systemctl stop ${n}`, `This takes ${n} offline.`], ['Restart', `systemctl restart ${n}`],
    ['Status', `systemctl status ${n} --no-pager`], ['Last logs', `journalctl -u ${n} -n 100 --no-pager`], ['Start at boot', `systemctl enable ${n}`],
  ],
}

const server: [group: string, commands: Command[]][] = [
  ['Find names', [['All containers', 'docker ps -a'], ['Running services', 'systemctl list-units --type=service --state=running --no-pager'], ['Failed services', 'systemctl --failed --no-pager']]],
  ['Performance', [['Load and memory', 'uptime; free -h'], ['Top processes', 'ps -eo pid,user,%cpu,%mem,etime,comm --sort=-%cpu | head -15'],
    ['Container usage', 'docker stats --no-stream'], ['Disk space', 'df -h; docker system df']]],
  ['Security', [['Firewall rules', 'ufw status numbered'], ['Listening ports', 'ss -tlnp'], ['Failed SSH logins', 'journalctl -t sshd --since -24h --no-pager | grep -c "Failed\\|Invalid user"'],
    ['Recent logins', 'last -ai | head -20'], ['SSH keys', 'cat /root/.ssh/authorized_keys']]],
  ['Maintenance', [['List updates', 'apt update && apt list --upgradable'],
    ['Install updates', 'apt update && apt upgrade -y', 'This upgrades packages and can restart services.'],
    ['Clear build cache', 'docker builder prune -f', 'This deletes the Docker build cache; the next builds will be slower.'],
    ['Reboot server', 'reboot', 'This takes the whole server and every app on it offline until it starts again.']]],
  ['Monitoring agent', [['Agent status', 'systemctl status monitor-agent --no-pager'], ['Restart agent', 'systemctl restart monitor-agent'], ['Agent logs', 'journalctl -u monitor-agent -n 50 --no-pager']]],
]

/** Wraps a command for SSH. Single quotes keep the local shell from interpreting it. */
const overSSH = (target: string, command: string) => `ssh ${target} '${command.replace(/'/g, `'\\''`)}'`

function Buttons({ commands, target, onCopy }: { commands: Command[]; target: string; onCopy: (text: string, danger?: string) => void }) {
  return (
    <div className="flex flex-wrap gap-2">
      {commands.map(([label, command, danger]) => (
        <button key={label} className="btn" title={overSSH(target, command)} disabled={!safeTarget.test(target)}
          style={danger ? { borderColor: 'var(--crit)' } : undefined} onClick={() => onCopy(overSSH(target, command), danger)}>{label}</button>
      ))}
    </div>
  )
}

export function ControlPanel({ id, ip }: { id: number; ip?: string }) {
  const stored = (key: string, fallback: string) => localStorage.getItem(`control.${id}.${key}`) ?? fallback
  const [target, setTarget] = useState(() => stored('target', ip ? `root@${ip}` : ''))
  const [names, setNames] = useState<string[]>(() => JSON.parse(stored('names', '[]')))
  const [kind, setKind] = useState('Docker container')
  const [name, setName] = useState('')
  const [copied, setCopied] = useState('')
  const services = useData<Row[]>(`/services?server=${id}`, false)

  const copy = (text: string, danger?: string) => {
    if (danger && !confirm(`${danger}\n\nCopy this command?\n${text}`)) return
    navigator.clipboard.writeText(text).then(() => setCopied(text), () => setCopied('Could not copy. Select and copy it yourself: ' + text))
  }
  const save = (next: string[]) => { setNames(next); localStorage.setItem(`control.${id}.names`, JSON.stringify(next)) }
  const add = (e: React.FormEvent) => {
    e.preventDefault()
    const entry = `${kind}|${name.trim()}`
    if (safeName.test(name.trim()) && !names.includes(entry)) save([...names, entry])
    setName('')
  }
  const listed = [...new Set([...names, ...(services.data ?? []).map((s) => `System service|${s.unit}`)])]
    .map((e) => e.split('|')).filter(([k, n]) => apps[k] && safeName.test(n ?? ''))

  return (
    <div className="space-y-3">
      <section className="panel space-y-2 p-3">
        <p>Buttons copy a command. Nothing runs until you paste it into your own terminal.</p>
        <label className="flex flex-wrap items-center gap-2">SSH target
          <input value={target} placeholder="root@203.0.113.10" onChange={(e) => { setTarget(e.target.value.trim()); localStorage.setItem(`control.${id}.target`, e.target.value.trim()) }} />
        </label>
        {!safeTarget.test(target) && <p role="alert">Enter the SSH target as user@host to enable the buttons.</p>}
        <p role="status" className="break-all text-xs" style={{ fontFamily: 'monospace' }}>{copied && `Copied: ${copied}`}</p>
      </section>

      <section className="panel space-y-3 p-3">
        <h2 className="font-semibold">Apps</h2>
        <form onSubmit={add} className="flex flex-wrap items-center gap-2">
          <select aria-label="Type" value={kind} onChange={(e) => setKind(e.target.value)}>{Object.keys(apps).map((k) => <option key={k}>{k}</option>)}</select>
          <input aria-label="Name" placeholder="exact name, e.g. invoshop-api-1" value={name} onChange={(e) => setName(e.target.value)}
            pattern="[A-Za-z0-9_][A-Za-z0-9_.@:\-]*" required />
          <button className="btn btn-primary">Add app</button>
        </form>
        {!listed.length && <p className="muted">No apps yet. Copy “All containers” below to find their names, then add them here.</p>}
        {listed.map(([k, n]) => (
          <div key={k + n} className="space-y-1">
            <div className="flex items-center gap-2"><strong>{n}</strong><span className="muted text-xs">{k}</span>
              {names.includes(`${k}|${n}`) && <button className="muted text-xs underline" onClick={() => save(names.filter((x) => x !== `${k}|${n}`))}>remove</button>}</div>
            <Buttons commands={apps[k](n)} target={target} onCopy={copy} />
          </div>
        ))}
      </section>

      {server.map(([group, commands]) => (
        <section key={group} className="panel space-y-2 p-3">
          <h2 className="font-semibold">{group}</h2>
          <Buttons commands={commands} target={target} onCopy={copy} />
        </section>
      ))}
    </div>
  )
}

export function Control() {
  const { data } = useData<{ items: Row[] }>('/servers?size=500', false)
  const [chosen, setChosen] = useState('')
  if (!data) return <p className="muted">Loading…</p>
  const s = data.items.find((x) => String(x.id) === chosen) ?? data.items[0]
  if (!s) return <p className="muted">No servers yet.</p>
  return (
    <Page title="Server control" actions={<select aria-label="Server" value={s.id} onChange={(e) => setChosen(e.target.value)}>
      {data.items.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}</select>}>
      <ControlPanel key={s.id} id={s.id} ip={s.ip} />
    </Page>
  )
}

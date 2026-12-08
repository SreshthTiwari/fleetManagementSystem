import { useState } from 'react'
import { probeRole, setToken } from '../api'

export default function Login({ onDone, message }: { onDone: () => void; message?: string }) {
  const [t, setT] = useState('')
  const [err, setErr] = useState(message ?? '')
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setToken(t.trim())
    try {
      if ((await probeRole()) === 'ok') return onDone()
      setErr('Token rejected.')
    } catch {
      setErr('Cannot reach the API.')
    }
  }
  return (
    <div className="flex h-full items-center justify-center bg-paper">
      <form onSubmit={submit} className="w-80 space-y-3">
        <h1 className="text-[15px] font-semibold">Distributed fleet management system</h1>
        <p className="text-muted">Enter an API token. Roles: operator (approve actions, dispatch), agent, viewer (read-only). Local defaults are listed in docs/api.md.</p>
        <input autoFocus type="password" value={t} onChange={(e) => setT(e.target.value)} placeholder="Bearer token"
          className="w-full border border-rule bg-panel px-3 py-2 outline-none focus:border-ink" />
        {err && <p className="text-hot">{err}</p>}
        <button className="w-full rounded-sm bg-ink py-2 text-paper">Connect</button>
      </form>
    </div>
  )
}

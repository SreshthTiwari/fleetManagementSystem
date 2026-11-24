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
    <div className="flex h-full items-center justify-center">
      <form onSubmit={submit} className="w-96 space-y-3 rounded-lg border border-slate-700 bg-slate-900 p-6">
        <h1 className="text-lg font-semibold">FleetMind</h1>
        <p className="text-sm text-slate-400">Enter an API token. Roles: <b>operator</b> (approve actions, dispatch), <b>agent</b>, <b>viewer</b> (read-only). Local defaults are listed in docs/api.md.</p>
        <input autoFocus type="password" value={t} onChange={(e) => setT(e.target.value)} placeholder="Bearer token"
          className="w-full rounded border border-slate-700 bg-slate-950 px-3 py-2 text-sm" />
        {err && <p className="text-sm text-red-300">{err}</p>}
        <button className="w-full rounded bg-sky-600 py-2 text-sm font-medium text-white">Connect</button>
      </form>
    </div>
  )
}

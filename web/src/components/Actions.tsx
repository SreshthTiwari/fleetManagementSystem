import { useState } from 'react'
import { api } from '../api'
import type { Action } from '../types'

export default function Actions({ items, onSelect }: { items: Action[]; onSelect: (id: string) => void }) {
  const [busy, setBusy] = useState<string | null>(null)
  const [err, setErr] = useState('')
  const pending = items.filter((a) => a.status === 'pending')
  const recent = items.filter((a) => a.status !== 'pending').slice(0, 8)

  const decide = async (id: string, verb: 'approve' | 'reject') => {
    setBusy(id)
    setErr('')
    try {
      await api.decide(id, verb)
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(null)
    }
  }
  return (
    <section>
      <h2 className="mb-2 text-xs font-semibold uppercase tracking-wide text-slate-400">Awaiting approval ({pending.length})</h2>
      {err && <p className="mb-2 rounded bg-red-950 px-2 py-1 text-xs text-red-200">{err}</p>}
      <ul className="space-y-2">
        {pending.length === 0 && <li className="text-sm text-slate-500">Nothing pending.</li>}
        {pending.map((a) => (
          <li key={a.id} className="rounded border border-amber-800/60 bg-amber-950/30 p-2 text-xs">
            <div className="flex items-center gap-2">
              <span className="font-semibold text-amber-200">{a.action.replace(/_/g, ' ')}</span>
              <button onClick={() => onSelect(a.vehicle_id)} className="font-mono text-sky-300 hover:underline">{a.vehicle_id}</button>
              <span className="ml-auto rounded bg-slate-800 px-1.5 py-0.5 text-[10px] text-slate-300">{a.requested_by === 'agent' ? 'AI proposed' : `by ${a.requested_by}`}</span>
            </div>
            <p className="mt-1 text-slate-300">{a.reason}</p>
            <div className="mt-2 flex gap-2">
              <button disabled={busy === a.id} onClick={() => decide(a.id, 'approve')} className="rounded bg-emerald-600 px-2 py-1 text-white disabled:opacity-50">Approve &amp; execute</button>
              <button disabled={busy === a.id} onClick={() => decide(a.id, 'reject')} className="rounded border border-slate-600 px-2 py-1 text-slate-300 disabled:opacity-50">Reject</button>
            </div>
          </li>
        ))}
      </ul>
      {recent.length > 0 && (
        <>
          <h3 className="mb-1 mt-4 text-xs font-semibold uppercase tracking-wide text-slate-500">Recent decisions</h3>
          <ul className="space-y-1 text-xs text-slate-400">
            {recent.map((a) => <li key={a.id}><span className="font-mono">{a.vehicle_id}</span> {a.action.replace(/_/g, ' ')}: <span className="text-slate-200">{a.status}</span></li>)}
          </ul>
        </>
      )}
    </section>
  )
}

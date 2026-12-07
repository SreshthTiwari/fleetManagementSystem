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
      {err && <p className="mb-3 text-hot">{err}</p>}
      {pending.length === 0 && <p className="text-muted">Nothing is waiting for approval.</p>}
      <ul className="-mx-4 divide-y divide-rule">
        {pending.map((a) => (
          <li key={a.id} className="px-4 py-2.5">
            <div className="flex items-center gap-2">
              <span className="font-medium">{a.action.replace(/_/g, ' ')}</span>
              <button onClick={() => onSelect(a.vehicle_id)} className="font-mono text-xs text-blue hover:underline">{a.vehicle_id}</button>
              <span className="ml-auto text-xs text-muted">{a.requested_by === 'agent' ? 'proposed by the assistant' : `by ${a.requested_by}`}</span>
            </div>
            <p className="mt-0.5 text-muted">{a.reason}</p>
            <div className="mt-2 flex items-center gap-3">
              <button disabled={busy === a.id} onClick={() => decide(a.id, 'approve')} className="rounded-sm bg-ink px-2.5 py-1 text-xs text-paper disabled:opacity-50">Approve</button>
              <button disabled={busy === a.id} onClick={() => decide(a.id, 'reject')} className="text-xs text-muted underline-offset-2 hover:underline disabled:opacity-50">Reject</button>
            </div>
          </li>
        ))}
      </ul>
      {recent.length > 0 && (
        <>
          <h3 className="mb-1 mt-5 text-xs text-faint">Decided</h3>
          <ul className="space-y-0.5 text-muted">
            {recent.map((a) => <li key={a.id}><span className="font-mono text-xs">{a.vehicle_id}</span> {a.action.replace(/_/g, ' ')}, {a.status}</li>)}
          </ul>
        </>
      )}
    </section>
  )
}

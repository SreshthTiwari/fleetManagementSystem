import { useEffect, useState } from 'react'
import { api } from '../api'
import { kindLabel } from '../lib'
import type { Incident, Vehicle } from '../types'
import Sparkline from './Sparkline'

interface Props {
  vehicle: Vehicle
  incidents: Incident[]
  onClose: () => void
  onMessage: (m: string) => void
}

export default function VehiclePanel({ vehicle, incidents, onClose, onMessage }: Props) {
  const [health, setHealth] = useState<number | null>(null)
  const [batt, setBatt] = useState<number[]>([])
  const [trips, setTrips] = useState<{ id: string; status: string }[]>([])
  const [proposing, setProposing] = useState<string | null>(null)
  const [reason, setReason] = useState('')

  useEffect(() => {
    let live = true
    api.vehicle(vehicle.id).then((r) => live && setHealth(r.battery_health?.drain_pct_per_km ?? null)).catch(() => undefined)
    api.telemetry(vehicle.id).then((r) => live && setBatt(r.samples.map((s) => s.battery_pct).reverse())).catch(() => undefined)
    api.vehicleTrips(vehicle.id).then((r) => live && setTrips(r.trips)).catch(() => undefined)
    return () => {
      live = false
    }
  }, [vehicle.id])

  const mine = incidents.filter((i) => i.vehicle_id === vehicle.id)
  const submit = async () => {
    if (!proposing) return
    try {
      const a = await api.propose(vehicle.id, proposing, reason)
      onMessage(`Proposed ${a.action} for ${a.vehicle_id}: awaiting approval`)
      setProposing(null)
      setReason('')
    } catch (e) {
      onMessage((e as Error).message)
    }
  }

  return (
    <div className="w-72 border border-rule bg-panel p-3 shadow-sm">
      <div className="flex items-center justify-between">
        <h3 className="font-mono font-medium">{vehicle.id}</h3>
        <button onClick={onClose} aria-label="Close vehicle panel" className="text-muted hover:text-ink">✕</button>
      </div>
      <dl className="mt-2 grid grid-cols-[4rem_1fr] gap-y-0.5">
        <dt className="text-muted">status</dt><dd>{vehicle.status.replace('_', ' ')}</dd>
        <dt className="text-muted">battery</dt><dd>{vehicle.battery.toFixed(1)}%</dd>
        <dt className="text-muted">speed</dt><dd>{vehicle.speed.toFixed(0)} km/h</dd>
        <dt className="text-muted">drain</dt>
        <dd>{health == null ? 'no data' : `${health.toFixed(2)} %/km (model 0.30)`}</dd>
      </dl>
      {batt.length > 1 && <div className="mt-2"><Sparkline label="battery history" values={batt} color="#1a1a1a" format={(n) => n.toFixed(0) + '%'} /></div>}
      {mine.length > 0 && (
        <ul className="mt-2 space-y-1 text-hot">
          {mine.map((i) => <li key={i.id}>{kindLabel(i.kind)}: {i.summary}</li>)}
        </ul>
      )}
      {trips.length > 0 && <p className="mt-2 text-muted">recent trips: {trips.map((t) => `${t.id.slice(5, 11)} ${t.status}`).join(', ')}</p>}
      <div className="mt-3 flex flex-wrap gap-x-3 gap-y-1">
        {['force_charge', 'return_to_depot', 'resume'].map((a) => (
          <button key={a} onClick={() => setProposing(a)} className="text-ink underline decoration-rule underline-offset-4 hover:decoration-ink">
            {a.replace(/_/g, ' ')}
          </button>
        ))}
      </div>
      {proposing && (
        <div className="mt-2 space-y-1.5">
          <textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} placeholder="Reason (min 10 characters)"
            className="w-full border border-rule bg-paper p-1.5 outline-none focus:border-ink" />
          <div className="flex items-center gap-3">
            <button disabled={reason.trim().length < 10} onClick={submit} className="rounded-sm bg-ink px-2.5 py-1 text-xs text-paper disabled:opacity-40">Propose {proposing.replace(/_/g, ' ')}</button>
            <button onClick={() => setProposing(null)} className="text-xs text-muted">cancel</button>
          </div>
          <p className="text-xs text-faint">Creates a pending proposal. Nothing reaches the vehicle until it is approved in the Actions tab.</p>
        </div>
      )}
    </div>
  )
}

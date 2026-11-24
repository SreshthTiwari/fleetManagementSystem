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
    <div className="w-80 rounded-lg border border-slate-700 bg-slate-900/95 p-3 text-sm shadow-xl backdrop-blur">
      <div className="flex items-center justify-between">
        <h3 className="font-mono font-semibold text-slate-100">{vehicle.id}</h3>
        <button onClick={onClose} aria-label="Close vehicle panel" className="text-slate-400 hover:text-white">✕</button>
      </div>
      <dl className="mt-2 grid grid-cols-3 gap-x-2 gap-y-1 text-xs">
        <dt className="text-slate-500">status</dt><dd className="col-span-2 text-slate-200">{vehicle.status}</dd>
        <dt className="text-slate-500">battery</dt><dd className="col-span-2 text-slate-200">{vehicle.battery.toFixed(1)}%</dd>
        <dt className="text-slate-500">speed</dt><dd className="col-span-2 text-slate-200">{vehicle.speed.toFixed(0)} km/h</dd>
        <dt className="text-slate-500">drain</dt>
        <dd className="col-span-2 text-slate-200">{health == null ? 'no data' : `${health.toFixed(2)} %/km (model 0.30)`}</dd>
      </dl>
      {batt.length > 1 && <div className="mt-2"><Sparkline label="battery history" values={batt} color="#38bdf8" format={(n) => n.toFixed(0) + '%'} /></div>}
      {mine.length > 0 && (
        <ul className="mt-2 space-y-1 text-xs">
          {mine.map((i) => <li key={i.id} className="rounded bg-red-950/60 px-2 py-1 text-red-200">{kindLabel(i.kind)}: {i.summary}</li>)}
        </ul>
      )}
      {trips.length > 0 && <p className="mt-2 text-xs text-slate-400">recent trips: {trips.map((t) => `${t.id.slice(5, 11)} ${t.status}`).join(', ')}</p>}
      <div className="mt-3 flex flex-wrap gap-1.5">
        {['force_charge', 'return_to_depot', 'resume'].map((a) => (
          <button key={a} onClick={() => setProposing(a)} className="rounded border border-slate-700 px-2 py-1 text-xs text-slate-300 hover:bg-slate-800">
            {a.replace(/_/g, ' ')}
          </button>
        ))}
      </div>
      {proposing && (
        <div className="mt-2 space-y-1.5">
          <textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} placeholder="Reason (min 10 characters)"
            className="w-full rounded border border-slate-700 bg-slate-950 p-1.5 text-xs" />
          <div className="flex gap-2">
            <button disabled={reason.trim().length < 10} onClick={submit} className="rounded bg-sky-600 px-2 py-1 text-xs text-white disabled:opacity-40">Propose {proposing.replace(/_/g, ' ')}</button>
            <button onClick={() => setProposing(null)} className="text-xs text-slate-400">cancel</button>
          </div>
          <p className="text-[11px] text-slate-500">Creates a pending proposal. Nothing is sent to the vehicle until approved in the Actions tab.</p>
        </div>
      )}
    </div>
  )
}

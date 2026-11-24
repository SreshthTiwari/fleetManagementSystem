import { useCallback, useMemo, useState } from 'react'
import type { LatLng } from 'leaflet'
import { api, clearToken, getToken } from './api'
import Actions from './components/Actions'
import Assistant from './components/Assistant'
import Incidents from './components/Incidents'
import Login from './components/Login'
import MapView from './components/MapView'
import SummaryTiles from './components/Summary'
import SystemPanel from './components/SystemPanel'
import VehiclePanel from './components/VehiclePanel'
import { useFleetStream } from './useFleetStream'
import type { Trip } from './types'

type Tab = 'incidents' | 'actions' | 'assistant'

export default function App() {
  const [authed, setAuthed] = useState(!!getToken())
  if (!authed) return <Login onDone={() => setAuthed(true)} />
  return <Dashboard onLogout={() => { clearToken(); setAuthed(false) }} />
}

function Dashboard({ onLogout }: { onLogout: () => void }) {
  const [toast, setToast] = useState('')
  const flash = useCallback((m: string) => { setToast(m); setTimeout(() => setToast(''), 5000) }, [])
  const s = useFleetStream()
  const [tab, setTab] = useState<Tab>('incidents')
  const [selected, setSelected] = useState<string | null>(null)
  const [rideMode, setRideMode] = useState(false)
  const [lastTrip, setLastTrip] = useState<Trip | null>(null)

  const pendingCount = s.actions.filter((a) => a.status === 'pending').length
  const highlight = useMemo(() => s.incidents.filter((i) => i.severity >= 3).map((i) => i.vehicle_id), [s.incidents])
  const vehicle = selected ? s.vehicles.current.get(selected) : undefined

  const onRide = useCallback(async (a: LatLng, b: LatLng) => {
    setRideMode(false)
    try {
      const t = await api.requestRide({ pickup_lat: a.lat, pickup_lon: a.lng, drop_lat: b.lat, drop_lon: b.lng })
      setLastTrip(t)
      if (t.vehicle_id) setSelected(t.vehicle_id)
      flash(`Assigned ${t.vehicle_id}, pickup ETA ${Math.round(t.eta_pickup_s ?? 0)} s`)
    } catch (e) {
      flash((e as Error).message)
    }
  }, [flash])

  return (
    <div className="flex h-full flex-col">
      <header className="flex flex-wrap items-center gap-3 border-b border-slate-800 px-4 py-2">
        <h1 className="text-base font-semibold tracking-tight">FleetMind</h1>
        <span className={`rounded-full px-2 py-0.5 text-[11px] ${s.conn === 'open' ? 'bg-emerald-900 text-emerald-200' : 'bg-amber-900 text-amber-200'}`}>
          {s.conn === 'open' ? 'live' : s.conn}
        </span>
        <SummaryTiles s={s.summary} open={s.incidents.length} />
        <div className="ml-auto flex items-center gap-2">
          <button onClick={() => { setRideMode((m) => !m); setLastTrip(null) }}
            className={`rounded border px-3 py-1 text-sm ${rideMode ? 'border-emerald-500 bg-emerald-950 text-emerald-200' : 'border-slate-700 text-slate-300 hover:bg-slate-800'}`}>
            {rideMode ? 'Click pickup, then drop-off…' : 'Request ride'}
          </button>
          <button onClick={onLogout} className="text-sm text-slate-400 hover:text-white">Sign out</button>
        </div>
      </header>

      <main className="flex min-h-0 flex-1">
        <div className="relative min-w-0 flex-1">
          <MapView vehicles={s.vehicles.current} tick={s.tick} selected={selected} highlight={highlight} onSelect={setSelected}
            rideMode={rideMode} onRidePoints={onRide} lastTrip={lastTrip} />
          {vehicle && (
            <div className="absolute bottom-4 left-4 z-[1000]">
              <VehiclePanel vehicle={vehicle} incidents={s.incidents} onClose={() => setSelected(null)} onMessage={flash} />
            </div>
          )}
          {toast && <div role="status" className="absolute left-1/2 top-4 z-[1000] -translate-x-1/2 rounded bg-slate-800 px-4 py-2 text-sm shadow-lg">{toast}</div>}
          <Legend />
        </div>

        <aside className="flex w-[26rem] shrink-0 flex-col border-l border-slate-800 bg-slate-950">
          <div className="border-b border-slate-800 p-4"><SystemPanel s={s} /></div>
          <nav className="flex border-b border-slate-800 text-sm" role="tablist">
            {(['incidents', 'actions', 'assistant'] as Tab[]).map((t) => (
              <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}
                className={`flex-1 px-3 py-2 capitalize ${tab === t ? 'border-b-2 border-sky-500 text-white' : 'text-slate-400 hover:text-slate-200'}`}>
                {t}{t === 'actions' && pendingCount > 0 && <span className="ml-1.5 rounded-full bg-amber-600 px-1.5 text-[11px] text-white">{pendingCount}</span>}
              </button>
            ))}
          </nav>
          <div className="min-h-0 flex-1 overflow-y-auto p-4">
            {tab === 'incidents' && <Incidents items={s.incidents} selected={selected} onSelect={setSelected} />}
            {tab === 'actions' && <Actions items={s.actions} onSelect={setSelected} />}
            {tab === 'assistant' && <Assistant onSelect={setSelected} />}
          </div>
        </aside>
      </main>
    </div>
  )
}

function Legend() {
  const items: [string, string][] = [['idle', '#38bdf8'], ['en route', '#fbbf24'], ['on trip', '#4ade80'], ['charging', '#c084fc'], ['fault', '#f87171'], ['offline', '#64748b']]
  return (
    <div className="absolute bottom-4 right-4 z-[1000] rounded border border-slate-700 bg-slate-900/90 px-3 py-2 text-xs">
      {items.map(([l, c]) => <div key={l} className="flex items-center gap-2"><span className="h-2 w-2" style={{ background: c }} />{l}</div>)}
      <div className="mt-1 flex items-center gap-2 text-slate-400"><span className="h-2.5 w-2.5 rounded-full border-2 border-red-400" />critical incident</div>
    </div>
  )
}

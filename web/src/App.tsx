import { useCallback, useMemo, useState } from 'react'
import type { LatLng } from 'leaflet'
import { api, clearToken, getToken } from './api'
import Actions from './components/Actions'
import DemoControls from './components/DemoControls'
import { DEMO } from './demo'
import Assistant from './components/Assistant'
import Incidents from './components/Incidents'
import Login from './components/Login'
import MapView from './components/MapView'
import SummaryTiles from './components/Summary'
import SystemPanel from './components/SystemPanel'
import VehiclePanel from './components/VehiclePanel'
import { useFleetStream } from './useFleetStream'
import { STATUS_COLOR, type Trip } from './types'

type Tab = 'incidents' | 'actions' | 'assistant'

export default function App() {
  const [authed, setAuthed] = useState(DEMO || !!getToken())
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
    <div className="flex h-full flex-col bg-paper">
      <header className="flex flex-wrap items-center gap-x-6 gap-y-1 border-b border-rule px-5 py-2.5">
        <h1 className="text-[15px] font-semibold">Distributed fleet management system</h1>
        <SummaryTiles s={s.summary} open={s.incidents.length} />
        {s.conn !== 'open' && <span className="text-warn">{s.conn}</span>}
        <div className="ml-auto flex items-center gap-4">
          {DEMO && <DemoControls onMessage={flash} />}
          <button onClick={() => { setRideMode((m) => !m); setLastTrip(null) }}
            className={`rounded-sm px-3 py-1.5 ${rideMode ? 'bg-blue text-white' : 'bg-ink text-paper'}`}>
            {rideMode ? 'Click pickup, then drop-off' : 'Request ride'}
          </button>
          {!DEMO && <button onClick={onLogout} className="text-muted hover:text-ink">Sign out</button>}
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
          {toast && <div role="status" className="absolute left-1/2 top-4 z-[1000] -translate-x-1/2 rounded-sm bg-ink px-4 py-2 text-paper shadow-md">{toast}</div>}
          <Legend />
        </div>

        <aside className="flex w-[24rem] shrink-0 flex-col border-l border-rule bg-panel">
          <nav className="flex gap-5 border-b border-rule px-4" role="tablist">
            {(['incidents', 'actions', 'assistant'] as Tab[]).map((t) => (
              <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}
                className={`-mb-px border-b py-2.5 capitalize ${tab === t ? 'border-ink text-ink' : 'border-transparent text-muted hover:text-ink'}`}>
                {t}
                {t === 'incidents' && s.incidents.length > 0 && <span className="ml-1 text-muted">{s.incidents.length}</span>}
                {t === 'actions' && pendingCount > 0 && <span className="ml-1 text-warn">{pendingCount}</span>}
              </button>
            ))}
          </nav>
          <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
            {tab === 'incidents' && <Incidents items={s.incidents} selected={selected} onSelect={setSelected} />}
            {tab === 'actions' && <Actions items={s.actions} onSelect={setSelected} />}
            {tab === 'assistant' && <Assistant onSelect={setSelected} />}
          </div>
          <div className="border-t border-rule px-4 py-3"><SystemPanel s={s} /></div>
        </aside>
      </main>
    </div>
  )
}

function Legend() {
  const items: [string, string][] = [['idle', STATUS_COLOR.idle], ['en route', STATUS_COLOR.en_route], ['on trip', STATUS_COLOR.on_trip], ['charging', STATUS_COLOR.charging], ['fault', STATUS_COLOR.fault], ['offline', STATUS_COLOR.offline]]
  return (
    <div className="absolute bottom-6 right-4 z-[1000] border border-rule bg-panel/95 px-3 py-2 text-xs text-muted">
      {items.map(([l, c]) => <div key={l} className="flex items-center gap-2"><span className="h-2 w-2" style={{ background: c }} />{l}</div>)}
      <div className="mt-1 flex items-center gap-2"><span className="h-2.5 w-2.5 rounded-full border-2 border-[#d63a2f]" />critical incident</div>
    </div>
  )
}

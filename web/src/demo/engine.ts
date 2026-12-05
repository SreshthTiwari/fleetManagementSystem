import { STATUS, type Action, type Compact, type Incident, type Status, type Summary, type SystemStats, type Trip } from '../types'

/**
 * In-browser stand-in for the platform, used only by the static demo build
 * (VITE_DEMO=1). It is a small simulation, not the Go/Kafka pipeline: no events
 * are produced to a broker, and every latency it reports is measured here, in
 * this browser tab.
 *
 * What it does mirror from the real system: the incident kinds, the battery
 * detector rule (flag a 1.5 km window when loss exceeds 2.5x the 0.30 %/km model
 * plus 0.4 points), grid-indexed nearest-vehicle dispatch with the 25% / 12%
 * battery rules, and the action policy (the proposer cannot approve its own
 * action; no cancelling or charging a vehicle with a passenger aboard).
 */

export class DemoError extends Error {
  constructor(public status: number, message: string) {
    super(message)
  }
}

export type Msg = { t: string; d: unknown }
export type FaultKind = 'battery' | 'overheat' | 'comm'

export const TIMESCALE = 30 // simulated seconds per real second
export const TICK_MS = 500
const DT = (TICK_MS / 1000) * TIMESCALE // simulated seconds per tick
const MODEL_DRAIN = 0.3 // % battery per km
const SILENCE_TICKS = 16 // 8 s of wall-clock silence, as in the real processor
const CELL = 0.01 // grid cell size in degrees
const KM_LAT = 111
export const BBOX = { minLat: 37.72, maxLat: 37.805, minLon: -122.5, maxLon: -122.4 }
export const DEPOT: [number, number] = [37.7749, -122.4194]
const KM_LON = KM_LAT * Math.cos((DEPOT[0] * Math.PI) / 180)

export function distKm(aLat: number, aLon: number, bLat: number, bLon: number): number {
  return Math.hypot((aLat - bLat) * KM_LAT, (aLon - bLon) * KM_LON)
}

function mulberry32(seed: number) {
  let a = seed
  return () => {
    a |= 0
    a = (a + 0x6d2b79f5) | 0
    let t = Math.imul(a ^ (a >>> 15), 1 | a)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

export interface V {
  id: string
  lat: number
  lon: number
  status: Status
  battery: number
  speed: number
  heading: number
  dest: [number, number] | null
  trip: Trip | null
  passenger: boolean
  drainMult: number
  fault: FaultKind | null
  temp: number
  silent: number
  wkm: number // km driven in the current detector window
  wlost: number // battery points lost in that window
  drain: number | null // last measured %/km
  hist: { ts: string; battery_pct: number; speed_kph: number }[]
  trips: Trip[]
}

const ACTIONS = ['force_charge', 'return_to_depot', 'resume', 'cancel_trip']

function percentile(xs: number[], p: number): number {
  if (xs.length === 0) return 0
  const s = [...xs].sort((a, b) => a - b)
  return s[Math.min(s.length - 1, Math.floor((p / 100) * s.length))]
}

export class DemoEngine {
  readonly vehicles = new Map<string, V>()
  incidents: Incident[] = []
  actions: Action[] = []
  ticks = 0
  private rng: () => number
  private grid = new Map<string, V[]>()
  private listeners = new Set<(m: Msg) => void>()
  private timer: ReturnType<typeof setInterval> | null = null
  private tickMs: number[] = []
  private dispatchMs: number[] = []
  private lastSamples = 0

  constructor(n = 400, seed = 7, private scripted = true) {
    this.rng = mulberry32(seed)
    for (let i = 0; i < n; i++) {
      const [lat, lon] = this.randomPoint()
      const busy = this.rng() < 0.35
      const v: V = {
        id: `veh-${String(i + 1).padStart(6, '0')}`, lat, lon, status: busy ? 'on_trip' : 'idle',
        battery: 40 + this.rng() * 60, speed: 0, heading: this.rng() * 360, dest: busy ? this.randomPoint() : null,
        trip: null, passenger: busy, drainMult: 1, fault: null, temp: 45, silent: 0, wkm: 0, wlost: 0, drain: null, hist: [], trips: [],
      }
      this.vehicles.set(v.id, v)
    }
    this.rebuildGrid()
  }

  start() {
    if (!this.timer) this.timer = setInterval(() => this.step(), TICK_MS)
  }
  stop() {
    if (this.timer) clearInterval(this.timer)
    this.timer = null
  }

  /** Subscribes to the same message shapes the real WebSocket sends. Returns an unsubscribe function. */
  connect(handler: (m: Msg) => void): () => void {
    this.listeners.add(handler)
    handler({ t: 'snap', d: [...this.vehicles.values()].map(compact) })
    handler({ t: 'sum', d: this.summary() })
    handler({ t: 'sys', d: this.system() })
    return () => this.listeners.delete(handler)
  }
  private emit(m: Msg) {
    for (const l of this.listeners) l(m)
  }

  private randomPoint(): [number, number] {
    return [BBOX.minLat + this.rng() * (BBOX.maxLat - BBOX.minLat), BBOX.minLon + this.rng() * (BBOX.maxLon - BBOX.minLon)]
  }
  private hex(n: number): string {
    let s = ''
    for (let i = 0; i < n; i++) s += Math.floor(this.rng() * 16).toString(16)
    return s
  }

  // ---- simulation ----------------------------------------------------------

  step() {
    const t0 = performance.now()
    this.ticks++
    const changed: V[] = []
    for (const v of this.vehicles.values()) {
      if (v.fault === 'comm') {
        v.silent++
        if (v.silent > SILENCE_TICKS + 24) this.recover(v) // telemetry resumes after a while
        else {
          if (v.silent === 1) {
            v.status = 'offline'
            changed.push(v)
          }
          continue
        }
      }
      this.advance(v)
      changed.push(v)
    }
    this.rebuildGrid()
    this.detect()
    if (this.ticks % 4 === 0) {
      const ts = new Date().toISOString()
      for (const v of this.vehicles.values()) {
        if (v.fault === 'comm') continue
        v.hist.unshift({ ts, battery_pct: v.battery, speed_kph: v.speed })
        if (v.hist.length > 60) v.hist.pop()
      }
    }
    if (this.scripted) this.script()
    this.tickMs.push(performance.now() - t0)
    if (this.tickMs.length > 120) this.tickMs.shift()
    this.lastSamples = changed.length
    if (this.listeners.size) {
      this.emit({ t: 'v', d: changed.map(compact) })
      if (this.ticks % 2 === 0) {
        this.emit({ t: 'sum', d: this.summary() })
        this.emit({ t: 'sys', d: this.system() })
      }
    }
  }

  private advance(v: V) {
    if (v.fault === 'overheat') {
      const moving = v.status === 'on_trip' || v.status === 'en_route'
      v.temp = moving ? Math.min(112, v.temp + 3) : v.temp - 3
      if (v.temp < 95) v.fault = null
    } else if (v.temp > 45) v.temp = Math.max(45, v.temp - 2)

    if (v.status === 'charging') {
      v.speed = 0
      v.battery = Math.min(100, v.battery + 1.5)
      if (v.battery >= 85) v.status = 'idle'
      return
    }
    if (v.status === 'idle') {
      v.speed = 0
      v.battery = Math.max(0, v.battery - 0.0008 * DT)
      if (v.battery < 20) v.status = 'charging'
      else if (v.battery > 35 && !v.fault && this.rng() < 0.012) {
        v.status = 'on_trip'
        v.passenger = true
        v.dest = this.randomPoint()
      }
      return
    }
    if (!v.dest) {
      v.status = 'idle'
      return
    }
    const derate = v.fault === 'overheat' && v.temp > 105 ? 0.35 : 1
    v.speed = (28 + this.rng() * 10) * derate
    const dist = ((v.speed / 3.6) * DT) / 1000
    const remaining = distKm(v.lat, v.lon, v.dest[0], v.dest[1])
    const frac = remaining <= dist ? 1 : dist / remaining
    const nLat = v.lat + (v.dest[0] - v.lat) * frac
    const nLon = v.lon + (v.dest[1] - v.lon) * frac
    v.heading = (Math.atan2((v.dest[1] - v.lon) * KM_LON, (v.dest[0] - v.lat) * KM_LAT) * 180) / Math.PI
    if (v.heading < 0) v.heading += 360
    const moved = distKm(v.lat, v.lon, nLat, nLon)
    v.lat = nLat
    v.lon = nLon
    const loss = moved * MODEL_DRAIN * v.drainMult * (0.92 + this.rng() * 0.16)
    v.battery = Math.max(0, v.battery - loss)
    v.wkm += moved
    v.wlost += loss
    if (frac === 1) this.arrive(v)
    if (v.battery < 12) {
      v.status = 'charging' // limps to a stop; a trip in progress is abandoned
      v.passenger = false
      v.dest = null
      if (v.trip) v.trip.status = 'failed'
      v.trip = null
      v.speed = 0
    }
  }

  private arrive(v: V) {
    if (v.trip && v.status === 'en_route') {
      v.status = 'on_trip'
      v.passenger = true
      v.dest = [v.trip.drop_lat, v.trip.drop_lon]
      v.trip.status = 'in_progress'
      return
    }
    if (v.trip) v.trip.status = 'completed'
    v.trip = null
    v.status = 'idle'
    v.passenger = false
    v.dest = null
    v.speed = 0
  }

  // ---- incident detection ---------------------------------------------------

  private detect() {
    for (const v of this.vehicles.values()) {
      if (v.wkm >= 1.5) {
        const expected = v.wkm * MODEL_DRAIN
        const flagged = v.wlost > 2.5 * expected + 0.4
        v.drain = v.wlost / v.wkm
        if (flagged) {
          const x = v.drain / MODEL_DRAIN
          this.open(v, 'battery_degradation', x >= 6 ? 3 : 2,
            `battery drain ${v.drain.toFixed(2)} %/km, ${x.toFixed(1)}x the ${MODEL_DRAIN.toFixed(2)} model`,
            { drain_pct_per_km: +v.drain.toFixed(3), expected_pct_per_km: MODEL_DRAIN, window_km: +v.wkm.toFixed(2), battery_pct: +v.battery.toFixed(1), passenger: v.passenger })
        } else this.close(v, 'battery_degradation')
        v.wkm = 0
        v.wlost = 0
      }
      if (v.fault === 'comm' && v.silent === SILENCE_TICKS) {
        this.open(v, 'comm_failure', v.passenger ? 3 : 2,
          `no telemetry for ${(SILENCE_TICKS * TICK_MS) / 1000} s${v.passenger ? ' while carrying a passenger' : ''}`,
          { last_battery_pct: +v.battery.toFixed(1), silent_s: (SILENCE_TICKS * TICK_MS) / 1000, passenger: v.passenger, lat: +v.lat.toFixed(4), lon: +v.lon.toFixed(4) })
      }
      if (v.temp > 105) {
        this.open(v, 'motor_overheat', 3, `motor temperature ${v.temp.toFixed(0)} C${v.passenger ? ' with a passenger aboard' : ''}`,
          { motor_temp_c: Math.round(v.temp), threshold_c: 105, status: v.status, passenger: v.passenger })
      } else if (v.temp < 95) this.close(v, 'motor_overheat')
    }
  }

  private open(v: V, kind: string, severity: number, summary: string, evidence: Record<string, unknown>) {
    if (this.incidents.some((i) => i.vehicle_id === v.id && i.kind === kind)) return
    const inc: Incident = { id: `inc-${this.hex(16)}`, vehicle_id: v.id, kind, severity, status: 'open', detected_at: new Date().toISOString(), summary, evidence }
    this.incidents.unshift(inc)
    this.emit({ t: 'inc', d: inc })
  }
  private close(v: V, kind: string) {
    const i = this.incidents.find((x) => x.vehicle_id === v.id && x.kind === kind)
    if (!i) return
    this.incidents = this.incidents.filter((x) => x !== i)
    this.emit({ t: 'inc', d: { ...i, resolved: true } })
  }
  ack(id: string) {
    const i = this.incidents.find((x) => x.id === id)
    if (!i) throw new DemoError(404, 'incident not found')
    this.incidents = this.incidents.filter((x) => x !== i)
    this.emit({ t: 'inc', d: { ...i, resolved: true } })
  }

  // ---- fault injection ------------------------------------------------------

  /** Scripted start so a visitor sees incidents appear without doing anything. */
  private script() {
    if (this.ticks === 4) this.inject('battery')
    if (this.ticks === 14) this.inject('overheat')
    if (this.ticks === 30) this.inject('comm')
  }

  inject(kind: FaultKind): string {
    const all = [...this.vehicles.values()].filter((v) => !v.fault)
    const pick = (pred: (v: V) => boolean) => {
      const c = all.filter(pred)
      return c.length ? c[Math.floor(this.rng() * c.length)] : undefined
    }
    if (kind === 'battery') {
      const v = pick((v) => v.status === 'on_trip' && v.battery > 55) ?? pick((v) => v.battery > 55)
      if (!v) throw new DemoError(409, 'no suitable vehicle')
      v.fault = 'battery'
      v.drainMult = 8
      if (v.status === 'idle') {
        v.status = 'on_trip'
        v.passenger = true
        v.dest = this.randomPoint()
      }
      return `Battery fault injected on ${v.id}: it will drain 8x faster than the model`
    }
    if (kind === 'overheat') {
      const v = pick((v) => v.status === 'on_trip') ?? pick(() => true)
      if (!v) throw new DemoError(409, 'no suitable vehicle')
      v.fault = 'overheat'
      v.temp = Math.max(v.temp, 85)
      return `Motor overheating on ${v.id}${v.passenger ? ' (passenger aboard)' : ''}`
    }
    const seed = pick(() => true)
    if (!seed) throw new DemoError(409, 'no suitable vehicle')
    const near = all
      .filter((v) => v !== seed)
      .sort((a, b) => distKm(a.lat, a.lon, seed.lat, seed.lon) - distKm(b.lat, b.lon, seed.lat, seed.lon))
      .slice(0, 4)
    for (const v of [seed, ...near]) {
      v.fault = 'comm'
      v.silent = 0
    }
    return `Communication outage around ${seed.id}: 5 vehicles stop reporting`
  }

  private recover(v: V) {
    v.fault = null
    v.silent = 0
    if (v.status === 'offline') v.status = v.dest ? (v.trip && !v.passenger ? 'en_route' : 'on_trip') : 'idle'
    this.close(v, 'comm_failure')
  }

  // ---- dispatch ------------------------------------------------------------

  private eligible(v: V): boolean {
    return v.status === 'idle' && !v.fault && v.battery >= 25
  }
  private rebuildGrid() {
    this.grid.clear()
    for (const v of this.vehicles.values()) {
      if (!this.eligible(v)) continue
      const k = cellKey(v.lat, v.lon)
      const c = this.grid.get(k)
      if (c) c.push(v)
      else this.grid.set(k, [v])
    }
  }

  /** Nearest eligible vehicle using the grid index; expanding rings stop once no closer cell can exist. */
  nearest(lat: number, lon: number, tripKm = 0): V | null {
    const cx = Math.floor(lat / CELL)
    const cy = Math.floor(lon / CELL)
    let best: V | null = null
    let bd = Infinity
    const cellKm = Math.min(CELL * KM_LAT, CELL * KM_LON)
    for (let r = 0; r <= 40; r++) {
      for (let x = cx - r; x <= cx + r; x++) {
        for (let y = cy - r; y <= cy + r; y++) {
          if (Math.max(Math.abs(x - cx), Math.abs(y - cy)) !== r) continue
          for (const v of this.grid.get(`${x},${y}`) ?? []) {
            const d = distKm(lat, lon, v.lat, v.lon)
            if (d < bd && v.battery - (d + tripKm) * MODEL_DRAIN >= 12) {
              bd = d
              best = v
            }
          }
        }
      }
      if (best && bd <= r * cellKm) break
    }
    return best
  }

  /** Reference implementation for tests. */
  nearestBrute(lat: number, lon: number, tripKm = 0): V | null {
    let best: V | null = null
    let bd = Infinity
    for (const v of this.vehicles.values()) {
      if (!this.eligible(v)) continue
      const d = distKm(lat, lon, v.lat, v.lon)
      if (d < bd && v.battery - (d + tripKm) * MODEL_DRAIN >= 12) {
        bd = d
        best = v
      }
    }
    return best
  }

  requestRide(b: { pickup_lat: number; pickup_lon: number; drop_lat: number; drop_lon: number }): Trip {
    const t0 = performance.now()
    const tripKm = distKm(b.pickup_lat, b.pickup_lon, b.drop_lat, b.drop_lon)
    const v = this.nearest(b.pickup_lat, b.pickup_lon, tripKm)
    this.dispatchMs.push(performance.now() - t0)
    if (this.dispatchMs.length > 200) this.dispatchMs.shift()
    if (!v) throw new DemoError(409, 'no vehicle available near the pickup')
    const d = distKm(b.pickup_lat, b.pickup_lon, v.lat, v.lon)
    const trip: Trip = { id: `trip-${this.hex(8)}`, vehicle_id: v.id, status: 'assigned', ...b, eta_pickup_s: Math.round((d / 30) * 3600) }
    v.status = 'en_route'
    v.dest = [b.pickup_lat, b.pickup_lon]
    v.trip = trip
    v.trips.unshift(trip)
    const k = cellKey(v.lat, v.lon)
    this.grid.set(k, (this.grid.get(k) ?? []).filter((x) => x !== v)) // claimed: no second request can pick it
    this.emit({ t: 'v', d: [compact(v)] })
    return trip
  }

  // ---- actions (human-in-the-loop) -------------------------------------------

  propose(vehicleId: string, action: string, reason: string, by: 'operator' | 'agent' = 'operator'): Action {
    if (!this.vehicles.has(vehicleId)) throw new DemoError(404, 'vehicle not found')
    if (!ACTIONS.includes(action)) throw new DemoError(400, `unknown action ${action}`)
    if (reason.trim().length < 10) throw new DemoError(400, 'reason must be at least 10 characters')
    const a: Action = { id: `act-${this.hex(10)}`, vehicle_id: vehicleId, action, reason, status: 'pending', requested_by: by, decided_by: null, created_at: new Date().toISOString() }
    this.actions.unshift(a)
    this.emit({ t: 'action', d: a })
    return a
  }

  decide(id: string, verb: 'approve' | 'reject'): Action {
    const a = this.actions.find((x) => x.id === id)
    if (!a) throw new DemoError(404, 'action not found')
    if (a.status !== 'pending') throw new DemoError(409, `action is already ${a.status}`)
    if (verb === 'approve' && a.requested_by === 'operator')
      throw new DemoError(403, 'the proposer cannot approve its own action (in this demo, approve proposals made by the assistant)')
    a.decided_by = 'operator'
    if (verb === 'reject') {
      a.status = 'rejected'
      this.emit({ t: 'action', d: a })
      return a
    }
    try {
      this.execute(a)
      a.status = 'executed'
    } catch (e) {
      a.status = 'failed'
      this.emit({ t: 'action', d: a })
      throw e
    }
    this.emit({ t: 'action', d: a })
    return a
  }

  private execute(a: Action) {
    const v = this.vehicles.get(a.vehicle_id)!
    switch (a.action) {
      case 'force_charge':
        if (v.passenger) throw new DemoError(409, 'policy: vehicle has a passenger aboard')
        v.status = 'charging'
        v.dest = null
        v.speed = 0
        break
      case 'return_to_depot':
        if (v.passenger) throw new DemoError(409, 'policy: vehicle has a passenger aboard; pull it after drop-off')
        v.status = 'en_route'
        v.trip = null
        v.dest = [...DEPOT]
        break
      case 'cancel_trip':
        if (v.passenger) throw new DemoError(409, 'policy: cannot cancel a trip with a passenger aboard')
        if (!v.trip) throw new DemoError(409, 'vehicle has no trip to cancel')
        v.trip.status = 'cancelled'
        v.trip = null
        v.status = 'idle'
        v.dest = null
        break
      case 'resume':
        v.fault = null
        v.drainMult = 1
        v.silent = 0
        v.temp = Math.min(v.temp, 60)
        if (v.status === 'offline' || v.status === 'fault') v.status = 'idle'
        for (const k of ['battery_degradation', 'comm_failure', 'motor_overheat']) this.close(v, k)
        break
    }
    this.emit({ t: 'v', d: [compact(v)] })
  }

  // ---- reads used by the REST shim and the demo agent -------------------------

  summary(): Summary {
    const by: Record<string, number> = Object.fromEntries(STATUS.map((s) => [s, 0]))
    let sum = 0
    let low = 0
    for (const v of this.vehicles.values()) {
      by[v.status]++
      sum += v.battery
      if (v.battery < 25) low++
    }
    return { total: this.vehicles.size, by_status: by, avg_battery_pct: sum / this.vehicles.size, low_battery: low }
  }

  system(): SystemStats {
    const p = (q: number) => percentile(this.tickMs, q)
    const d = (q: number) => percentile(this.dispatchMs, q)
    const eps = (this.lastSamples * 1000) / TICK_MS
    return {
      events_per_s: eps, consumer_lag: 0, e2e_p99_ms: p(99), ws_clients: 1,
      processors: [{
        instance: 'in-browser engine', events_per_s: eps, lag: 0, vehicles: this.vehicles.size, mode: 'demo', dlq: 0,
        latency: { p50_ms: p(50), p95_ms: p(95), p99_ms: p(99), count: this.tickMs.length },
      }],
      dispatch: { count: this.dispatchMs.length, p50_ms: d(50), p95_ms: d(95), p99_ms: d(99) },
    }
  }

  vehicle(id: string): V {
    const v = this.vehicles.get(id)
    if (!v) throw new DemoError(404, 'vehicle not found')
    return v
  }

  drainRanking(n: number): { vehicle_id: string; drain_pct_per_km: number; ratio_to_model: number }[] {
    return [...this.vehicles.values()]
      .filter((v) => v.drain != null)
      .sort((a, b) => b.drain! - a.drain!)
      .slice(0, n)
      .map((v) => ({ vehicle_id: v.id, drain_pct_per_km: +v.drain!.toFixed(3), ratio_to_model: +(v.drain! / MODEL_DRAIN).toFixed(2) }))
  }

  medianDrain(): number | null {
    const d = [...this.vehicles.values()].map((v) => v.drain).filter((x): x is number => x != null)
    return d.length ? percentile(d, 50) : null
  }
}

function cellKey(lat: number, lon: number) {
  return `${Math.floor(lat / CELL)},${Math.floor(lon / CELL)}`
}

export function compact(v: V): Compact {
  return [v.id, v.lat, v.lon, STATUS.indexOf(v.status), v.battery, v.speed, v.heading]
}

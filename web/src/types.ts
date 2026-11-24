export const STATUS = ['idle', 'en_route', 'on_trip', 'charging', 'fault', 'offline'] as const
export type Status = (typeof STATUS)[number]

// Colours chosen to stay distinguishable on a dark basemap and for common
// colour-vision deficiencies (blue/orange/purple vs green/red pairs).
export const STATUS_COLOR: Record<Status, string> = {
  idle: '#38bdf8',
  en_route: '#fbbf24',
  on_trip: '#4ade80',
  charging: '#c084fc',
  fault: '#f87171',
  offline: '#64748b',
}

/** Compact vehicle as sent over the WebSocket: [id, lat, lon, status, battery, speed, heading]. */
export type Compact = [string, number, number, number, number, number, number]

export interface Vehicle {
  id: string
  lat: number
  lon: number
  status: Status
  battery: number
  speed: number
  heading: number
}

export interface Incident {
  id: string
  vehicle_id: string
  kind: string
  severity: number
  status?: string
  detected_at: string
  summary: string
  resolved?: boolean
  evidence?: Record<string, unknown>
}

export interface Summary {
  total: number
  by_status: Record<string, number>
  avg_battery_pct: number
  low_battery: number
}

export interface ProcessorHB {
  instance: string
  events_per_s: number
  lag: number
  vehicles: number
  mode: string
  dlq: number
  latency: { p50_ms: number; p95_ms: number; p99_ms: number; count: number }
}

export interface SystemStats {
  events_per_s: number
  consumer_lag: number
  e2e_p99_ms: number
  ws_clients: number
  processors: ProcessorHB[]
  dispatch: { count: number; p50_ms: number; p95_ms: number; p99_ms: number }
}

export interface Action {
  id: string
  vehicle_id: string
  action: string
  reason: string
  status: string
  requested_by: string
  decided_by: string | null
  created_at: string
}

export interface Trip {
  id: string
  vehicle_id: string | null
  status: string
  pickup_lat: number
  pickup_lon: number
  drop_lat: number
  drop_lon: number
  eta_pickup_s: number | null
}

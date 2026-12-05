import { DEMO } from './demo'
import { DemoError } from './demo/engine'
import { demoRequest } from './demo/router'
import type { Action, Incident, SystemStats, Trip } from './types'

const TOKEN_KEY = 'fleetmind.token'

export const getToken = () => sessionStorage.getItem(TOKEN_KEY) ?? ''
export const setToken = (t: string) => sessionStorage.setItem(TOKEN_KEY, t)
export const clearToken = () => sessionStorage.removeItem(TOKEN_KEY)

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message)
  }
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  if (DEMO) {
    try {
      return demoRequest(path, init) as T
    } catch (e) {
      if (e instanceof DemoError) throw new ApiError(e.status, e.message)
      throw e
    }
  }
  const res = await fetch(path, {
    ...init,
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${getToken()}`, ...init.headers },
  })
  if (!res.ok) {
    let msg = res.statusText
    try {
      msg = (await res.json()).error ?? msg
    } catch {
      /* non-JSON error body */
    }
    throw new ApiError(res.status, msg)
  }
  return res.status === 204 ? (undefined as T) : res.json()
}

export const api = {
  incidents: (q = 'status=open&limit=60') => request<{ incidents: Incident[] }>(`/api/v1/incidents?${q}`),
  actions: (status = '') => request<{ actions: Action[] }>(`/api/v1/actions${status ? `?status=${status}` : ''}`),
  decide: (id: string, verb: 'approve' | 'reject') => request<Action>(`/api/v1/actions/${id}/${verb}`, { method: 'POST' }),
  propose: (vehicle_id: string, action: string, reason: string, params?: Record<string, string>) =>
    request<Action>('/api/v1/actions', { method: 'POST', body: JSON.stringify({ vehicle_id, action, reason, params }) }),
  ack: (id: string) => request<void>(`/api/v1/incidents/${id}/ack`, { method: 'POST' }),
  vehicle: (id: string) => request<{ vehicle: Record<string, unknown>; battery_health: { drain_pct_per_km: number } | null }>(`/api/v1/vehicles/${id}`),
  telemetry: (id: string) => request<{ samples: { ts: string; battery_pct: number; speed_kph: number }[] }>(`/api/v1/vehicles/${id}/telemetry?limit=60`),
  vehicleTrips: (id: string) => request<{ trips: Trip[] }>(`/api/v1/vehicles/${id}/trips?limit=5`),
  system: () => request<SystemStats>('/api/v1/system'),
  requestRide: (b: { pickup_lat: number; pickup_lon: number; drop_lat: number; drop_lon: number }) =>
    request<Trip>('/api/v1/trips', { method: 'POST', body: JSON.stringify(b), headers: { 'Idempotency-Key': crypto.randomUUID() } }),
}

/** Role is learnt by probing a privileged endpoint-free route: operators may list actions and approve; we just try. */
export async function probeRole(): Promise<'ok' | 'unauthorized'> {
  try {
    await request('/api/v1/fleet/summary')
    return 'ok'
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) return 'unauthorized'
    throw e
  }
}

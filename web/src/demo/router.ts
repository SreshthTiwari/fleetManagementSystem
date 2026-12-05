import { getEngine } from './index'

/** Answers the dashboard's REST calls from the in-browser engine. Throws DemoError for HTTP-style failures. */
export function demoRequest(path: string, init: RequestInit = {}): unknown {
  const e = getEngine()
  const url = new URL(path, 'http://demo.local')
  const p = url.pathname.replace(/^\/api\/v1/, '')
  const q = url.searchParams
  const method = (init.method ?? 'GET').toUpperCase()
  const body = init.body ? JSON.parse(String(init.body)) : {}
  let m: RegExpMatchArray | null

  if (method === 'GET') {
    if (p === '/fleet/summary') return e.summary()
    if (p === '/system') return e.system()
    if (p === '/incidents') return { incidents: e.incidents.slice(0, Number(q.get('limit') ?? 60)) }
    if (p === '/actions') return { actions: e.actions.filter((a) => !q.get('status') || a.status === q.get('status')) }
    if ((m = p.match(/^\/vehicles\/([^/]+)$/))) {
      const v = e.vehicle(m[1])
      return { vehicle: { id: v.id, status: v.status, battery_pct: v.battery }, battery_health: v.drain == null ? null : { drain_pct_per_km: v.drain } }
    }
    if ((m = p.match(/^\/vehicles\/([^/]+)\/telemetry$/))) return { samples: e.vehicle(m[1]).hist }
    if ((m = p.match(/^\/vehicles\/([^/]+)\/trips$/))) return { trips: e.vehicle(m[1]).trips.slice(0, 5) }
  } else {
    if (p === '/trips') return e.requestRide(body)
    if (p === '/actions') return e.propose(body.vehicle_id, body.action, body.reason ?? '')
    if ((m = p.match(/^\/actions\/([^/]+)\/(approve|reject)$/))) return e.decide(m[1], m[2] as 'approve' | 'reject')
    if ((m = p.match(/^\/incidents\/([^/]+)\/ack$/))) {
      e.ack(m[1])
      return undefined
    }
  }
  throw new Error(`demo: no handler for ${method} ${path}`)
}

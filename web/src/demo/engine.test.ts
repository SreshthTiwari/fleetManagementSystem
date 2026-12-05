import { describe, expect, it } from 'vitest'
import { BBOX, DemoEngine, DemoError } from './engine'

const mk = (n = 400, seed = 7) => new DemoEngine(n, seed, false)
const run = (e: DemoEngine, ticks: number) => { for (let i = 0; i < ticks; i++) e.step() }
const pt = (f: number) => ({ lat: BBOX.minLat + f * (BBOX.maxLat - BBOX.minLat), lon: BBOX.minLon + f * (BBOX.maxLon - BBOX.minLon) })

describe('dispatch', () => {
  it('grid search returns the same vehicle as a brute-force scan', () => {
    const e = mk()
    run(e, 5)
    for (let i = 0; i < 60; i++) {
      const p = pt((i * 0.137) % 1)
      const a = e.nearest(p.lat, p.lon, 2)
      const b = e.nearestBrute(p.lat, p.lon, 2)
      expect(a?.id).toBe(b?.id)
    }
  })

  it('never assigns one vehicle to two rides, even when requests arrive back to back', () => {
    const e = mk(150)
    const used = new Set<string>()
    let assigned = 0
    for (let i = 0; i < 400; i++) {
      const a = pt((i * 0.071) % 1)
      const b = pt((i * 0.113 + 0.3) % 1)
      try {
        const t = e.requestRide({ pickup_lat: a.lat, pickup_lon: a.lon, drop_lat: b.lat, drop_lon: b.lon })
        expect(used.has(t.vehicle_id!)).toBe(false)
        used.add(t.vehicle_id!)
        assigned++
      } catch (err) {
        expect(err).toBeInstanceOf(DemoError)
        expect((err as DemoError).status).toBe(409)
      }
    }
    expect(assigned).toBeGreaterThan(0)
    expect(assigned).toBe(used.size)
  })

  it('does not dispatch faulted, low-battery or busy vehicles', () => {
    const e = mk(50)
    for (const v of e.vehicles.values()) v.battery = 10
    expect(e.nearest(37.75, -122.45)).toBeNull()
  })
})

describe('detection and policy', () => {
  it('flags an injected battery fault and not healthy vehicles', () => {
    const e = mk()
    e.inject('battery')
    run(e, 80)
    const kinds = e.incidents.filter((i) => i.kind === 'battery_degradation')
    expect(kinds.length).toBe(1)
    expect((kinds[0].evidence as { drain_pct_per_km: number }).drain_pct_per_km).toBeGreaterThan(0.75)
  })

  it('raises a comm_failure for every silent vehicle and clears it on recovery', () => {
    const e = mk()
    e.inject('comm')
    run(e, 20)
    expect(e.incidents.filter((i) => i.kind === 'comm_failure').length).toBe(5)
    run(e, 40)
    expect(e.incidents.filter((i) => i.kind === 'comm_failure').length).toBe(0)
  })

  it('the proposer cannot approve its own action, but may reject it', () => {
    const e = mk(20)
    const a = e.propose('veh-000001', 'force_charge', 'battery looks wrong to me')
    expect(() => e.decide(a.id, 'approve')).toThrow(/proposer/)
    expect(e.decide(a.id, 'reject').status).toBe('rejected')
  })

  it('refuses to cancel or charge a vehicle with a passenger aboard', () => {
    const e = mk(20)
    const v = e.vehicle('veh-000001')
    v.status = 'on_trip'
    v.passenger = true
    for (const act of ['cancel_trip', 'force_charge', 'return_to_depot']) {
      const a = e.propose(v.id, act, 'agent says so please', 'agent')
      expect(() => e.decide(a.id, 'approve')).toThrow(/passenger/)
      expect(a.status).toBe('failed')
    }
  })
})

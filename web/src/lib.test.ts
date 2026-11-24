import { describe, expect, it } from 'vitest'
import { applyVehicles, countByStatus, fmtMs, fmtNum, nearest } from './lib'
import type { Compact, Vehicle } from './types'

const row = (id: string, lat: number, lon: number, st: number): Compact => [id, lat, lon, st, 80, 30, 90]

describe('vehicle table', () => {
  it('snapshot replaces, delta merges', () => {
    const t = new Map<string, Vehicle>()
    applyVehicles(t, [row('a', 1, 1, 0), row('b', 2, 2, 1)], true)
    applyVehicles(t, [row('a', 5, 5, 2)], false)
    expect(t.size).toBe(2)
    expect(t.get('a')?.status).toBe('on_trip')
    applyVehicles(t, [row('c', 3, 3, 0)], true)
    expect(t.size).toBe(1)
  })
  it('counts by status including offline (code 5)', () => {
    const t = new Map<string, Vehicle>()
    applyVehicles(t, [row('a', 0, 0, 0), row('b', 0, 0, 5), row('c', 0, 0, 5)], true)
    const c = countByStatus(t)
    expect(c.idle).toBe(1)
    expect(c.offline).toBe(2)
  })
  it('unknown status code falls back to idle', () => {
    const t = new Map<string, Vehicle>()
    applyVehicles(t, [row('a', 0, 0, 99)], true)
    expect(t.get('a')?.status).toBe('idle')
  })
})

describe('hit testing', () => {
  const t = new Map<string, Vehicle>()
  applyVehicles(t, [row('near', 10, 10, 0), row('far', 50, 50, 0)], true)
  const project = (lat: number, lon: number) => ({ x: lon, y: lat })
  it('finds the closest vehicle inside the radius', () => {
    expect(nearest(t, project, 11, 11, 5)?.id).toBe('near')
  })
  it('returns null when nothing is close', () => {
    expect(nearest(t, project, 30, 30, 5)).toBeNull()
  })
})

describe('formatting', () => {
  it('formats latencies and counts', () => {
    expect(fmtMs(4.44)).toBe('4.4 ms')
    expect(fmtMs(250)).toBe('250 ms')
    expect(fmtMs(2500)).toBe('2.50 s')
    expect(fmtNum(52_300)).toBe('52.3k')
    expect(fmtNum(12)).toBe('12')
  })
})

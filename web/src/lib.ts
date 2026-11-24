import { STATUS, type Compact, type Status, type Vehicle } from './types'

export function toVehicle(c: Compact): Vehicle {
  return { id: c[0], lat: c[1], lon: c[2], status: STATUS[c[3]] ?? 'idle', battery: c[4], speed: c[5], heading: c[6] }
}

/** Applies a snapshot or delta to a vehicle table and returns how many entries changed. */
export function applyVehicles(table: Map<string, Vehicle>, rows: Compact[], replace: boolean): number {
  if (replace) table.clear()
  for (const r of rows) table.set(r[0], toVehicle(r))
  return rows.length
}

export function countByStatus(table: Map<string, Vehicle>): Record<Status, number> {
  const c = Object.fromEntries(STATUS.map((s) => [s, 0])) as Record<Status, number>
  for (const v of table.values()) c[v.status]++
  return c
}

export function fmtMs(ms: number): string {
  if (!isFinite(ms)) return '–'
  if (ms >= 1000) return (ms / 1000).toFixed(2) + ' s'
  return ms.toFixed(ms < 10 ? 1 : 0) + ' ms'
}

export function fmtNum(n: number): string {
  if (n >= 1e6) return (n / 1e6).toFixed(2) + 'M'
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k'
  return Math.round(n).toString()
}

export function kindLabel(k: string): string {
  return k.replace(/_/g, ' ')
}

/** Nearest vehicle to a screen point, within radius px, or null. */
export function nearest(
  table: Map<string, Vehicle>,
  project: (lat: number, lon: number) => { x: number; y: number },
  px: number,
  py: number,
  radius: number,
): Vehicle | null {
  let best: Vehicle | null = null
  let bd = radius * radius
  for (const v of table.values()) {
    const p = project(v.lat, v.lon)
    const d = (p.x - px) ** 2 + (p.y - py) ** 2
    if (d <= bd) {
      bd = d
      best = v
    }
  }
  return best
}

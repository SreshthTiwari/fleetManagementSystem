import type { Summary } from '../types'

/** One quiet line of figures instead of a row of tiles. */
export default function SummaryTiles({ s, open }: { s: Summary | null; open: number }) {
  const n = (k: string) => s?.by_status[k] ?? 0
  const parts: [string, string | number][] = s
    ? [['vehicles', s.total], ['on trip', n('on_trip')], ['idle', n('idle')], ['charging', n('charging')], ['offline', n('offline')], ['avg battery', `${s.avg_battery_pct.toFixed(0)}%`]]
    : []
  return (
    <div className="flex flex-wrap items-baseline gap-x-5 gap-y-0.5 text-muted">
      {parts.map(([l, v]) => (
        <span key={l}><span className="font-mono text-ink">{v}</span> {l}</span>
      ))}
      <span className={open > 0 ? 'text-hot' : ''}><span className="font-mono">{open}</span> open incidents</span>
    </div>
  )
}

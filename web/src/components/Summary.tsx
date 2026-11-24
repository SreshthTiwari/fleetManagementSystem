import { STATUS, STATUS_COLOR } from '../types'
import type { Summary } from '../types'

export default function SummaryTiles({ s, open }: { s: Summary | null; open: number }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Tile label="vehicles" value={s?.total ?? '–'} />
      {STATUS.map((st) => (
        <Tile key={st} label={st.replace('_', ' ')} value={s?.by_status[st] ?? 0} color={STATUS_COLOR[st]} />
      ))}
      <Tile label="open incidents" value={open} color={open > 0 ? '#f87171' : undefined} />
      <Tile label="avg battery" value={s ? `${s.avg_battery_pct.toFixed(0)}%` : '–'} />
    </div>
  )
}

function Tile({ label, value, color }: { label: string; value: string | number; color?: string }) {
  return (
    <div className="rounded-md border border-slate-800 bg-slate-900 px-3 py-1.5">
      <div className="flex items-center gap-1.5 text-[11px] uppercase tracking-wide text-slate-400">
        {color && <span className="inline-block h-2 w-2 rounded-sm" style={{ background: color }} />}
        {label}
      </div>
      <div className="font-mono text-lg leading-tight text-slate-100">{value}</div>
    </div>
  )
}

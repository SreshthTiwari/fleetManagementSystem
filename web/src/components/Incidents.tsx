import { kindLabel } from '../lib'
import type { Incident } from '../types'

const SEV = ['', 'bg-sky-900 text-sky-200', 'bg-amber-900 text-amber-200', 'bg-red-900 text-red-200']

export default function Incidents({ items, onSelect, selected }: { items: Incident[]; onSelect: (id: string) => void; selected: string | null }) {
  return (
    <section>
      <h2 className="mb-2 text-xs font-semibold uppercase tracking-wide text-slate-400">Open incidents ({items.length})</h2>
      <ul className="max-h-72 space-y-1 overflow-y-auto pr-1">
        {items.length === 0 && <li className="text-sm text-slate-500">No open incidents.</li>}
        {items.map((i) => (
          <li key={i.id}>
            <button
              onClick={() => onSelect(i.vehicle_id)}
              className={`w-full rounded border px-2 py-1.5 text-left text-xs hover:bg-slate-800 ${selected === i.vehicle_id ? 'border-sky-500' : 'border-slate-800'}`}
            >
              <div className="flex items-center gap-2">
                <span className={`rounded px-1.5 py-0.5 text-[10px] font-semibold ${SEV[i.severity] ?? SEV[1]}`}>S{i.severity}</span>
                <span className="font-medium text-slate-100">{kindLabel(i.kind)}</span>
                <span className="ml-auto font-mono text-slate-400">{i.vehicle_id}</span>
              </div>
              <div className="mt-0.5 truncate text-slate-400" title={i.summary}>{i.summary}</div>
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}

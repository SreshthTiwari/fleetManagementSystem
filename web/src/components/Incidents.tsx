import { kindLabel } from '../lib'
import type { Incident } from '../types'

const DOT = ['bg-faint', 'bg-faint', 'bg-warn', 'bg-hot']

export default function Incidents({ items, onSelect, selected }: { items: Incident[]; onSelect: (id: string) => void; selected: string | null }) {
  if (items.length === 0) return <p className="text-muted">No open incidents.</p>
  return (
    <ul className="-mx-4 divide-y divide-rule">
      {items.map((i) => (
        <li key={i.id}>
          <button onClick={() => onSelect(i.vehicle_id)} className={`block w-full px-4 py-2.5 text-left hover:bg-paper ${selected === i.vehicle_id ? 'bg-paper' : ''}`}>
            <div className="flex items-center gap-2">
              <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${DOT[i.severity] ?? DOT[1]}`} title={`severity ${i.severity}`} />
              <span className="font-medium">{kindLabel(i.kind)}</span>
              <span className="ml-auto font-mono text-xs text-muted">{i.vehicle_id}</span>
            </div>
            <div className="mt-0.5 pl-3.5 text-muted">{i.summary}</div>
          </button>
        </li>
      ))}
    </ul>
  )
}

import { DEMO } from '../demo'
import { fmtMs, fmtNum } from '../lib'
import type { Stream } from '../useFleetStream'

export default function SystemPanel({ s }: { s: Stream }) {
  const sys = s.system
  const rows: [string, string][] = [
    ['events / s', sys ? fmtNum(sys.events_per_s) : '–'],
    [DEMO ? 'tick p99' : 'end-to-end p99', sys ? fmtMs(sys.e2e_p99_ms) : '–'],
    ['consumer lag', sys ? fmtNum(sys.consumer_lag) : '–'],
    ['dispatch p99', sys && sys.dispatch.count > 0 ? fmtMs(sys.dispatch.p99_ms) : '–'],
  ]
  return (
    <section>
      <h2 className="mb-1 text-xs text-faint">{DEMO ? 'In-browser engine, measured in this tab' : 'Pipeline'}</h2>
      <dl className="grid grid-cols-2 gap-x-6 gap-y-0.5">
        {rows.map(([k, v]) => (
          <div key={k} className="flex justify-between"><dt className="text-muted">{k}</dt><dd className="font-mono">{v}</dd></div>
        ))}
      </dl>
      {sys && sys.processors.length === 0 && <p className="mt-2 text-hot">No processor heartbeat: the stream processor is not running.</p>}
    </section>
  )
}

import { fmtMs, fmtNum } from '../lib'
import type { Stream } from '../useFleetStream'
import Sparkline from './Sparkline'

export default function SystemPanel({ s }: { s: Stream }) {
  const sys = s.system
  return (
    <section className="space-y-3">
      <h2 className="text-xs font-semibold uppercase tracking-wide text-slate-400">Pipeline</h2>
      <div className="grid grid-cols-2 gap-3">
        <Sparkline label="events / s" values={s.history.map((h) => h.eps)} color="#4ade80" format={fmtNum} />
        <Sparkline label="e2e p99" values={s.history.map((h) => h.p99)} color="#fbbf24" format={fmtMs} />
        <Sparkline label="consumer lag" values={s.history.map((h) => h.lag)} color="#f87171" format={fmtNum} />
        <div className="text-xs text-slate-400">
          <div>dispatch p99</div>
          <div className="font-mono text-sm text-slate-100">{sys ? fmtMs(sys.dispatch.p99_ms) : '–'}</div>
          <div className="mt-2">ws clients</div>
          <div className="font-mono text-sm text-slate-100">{sys?.ws_clients ?? '–'}</div>
        </div>
      </div>
      {sys && sys.processors.length > 0 && (
        <table className="w-full text-left text-xs">
          <thead className="text-slate-500">
            <tr><th>processor</th><th className="text-right">ev/s</th><th className="text-right">p50</th><th className="text-right">p99</th><th className="text-right">lag</th></tr>
          </thead>
          <tbody className="font-mono text-slate-200">
            {sys.processors.map((p) => (
              <tr key={p.instance}>
                <td className="truncate pr-2" title={`${p.mode}, ${p.vehicles} vehicles, dlq ${p.dlq}`}>{p.instance}</td>
                <td className="text-right">{fmtNum(p.events_per_s)}</td>
                <td className="text-right">{fmtMs(p.latency.p50_ms)}</td>
                <td className="text-right">{fmtMs(p.latency.p99_ms)}</td>
                <td className="text-right">{fmtNum(p.lag)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {sys && sys.processors.length === 0 && <p className="text-xs text-amber-300">No processor heartbeat: the stream processor is not running.</p>}
    </section>
  )
}

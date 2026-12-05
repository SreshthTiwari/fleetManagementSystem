import { useRef, useState } from 'react'
import { getToken } from '../api'
import { DEMO, getEngine } from '../demo'
import { demoAsk } from '../demo/agent'

interface Ev { type: string; step: number; tool?: string; args?: Record<string, unknown>; text?: string; ms?: number }
interface Report {
  summary: string
  findings: { claim: string; evidence_ids: string[] }[]
  root_causes: { hypothesis: string; confidence: string; evidence_ids: string[] }[]
  recommended_actions: { action: string; vehicle_id?: string; rationale: string }[]
  insufficient_evidence: boolean
  confidence: string
}
interface Result {
  report: Report | null
  grounding: { claims: number; supported: number; ratio: number; invalid_evidence_ids?: string[] }
  proposed_action_ids: string[]
  injection_attempts: string[]
  usage: { input_tokens: number; output_tokens: number }
  latency_ms: number
  steps: number
  demo?: boolean
  error?: string
  unstructured_answer?: string
}

const EXAMPLES = [
  'Give me an overview of fleet health and anything that needs attention.',
  'Which vehicles have the worst battery drain and why?',
  'Are the current incidents isolated vehicle faults or a platform problem?',
]

export default function Assistant({ onSelect }: { onSelect: (id: string) => void }) {
  const [q, setQ] = useState('')
  const [events, setEvents] = useState<Ev[]>([])
  const [result, setResult] = useState<Result | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const abort = useRef<AbortController | null>(null)

  const ask = async (question: string) => {
    if (!question.trim() || busy) return
    setBusy(true)
    setEvents([])
    setResult(null)
    setError('')
    abort.current = new AbortController()
    try {
      if (DEMO) {
        setResult(await demoAsk(question, getEngine(), (ev) => setEvents((cur) => [...cur, ev]), abort.current.signal))
        return
      }
      const res = await fetch('/assistant/v1/ask?stream=1', {
        method: 'POST',
        signal: abort.current.signal,
        headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${getToken()}` },
        body: JSON.stringify({ question }),
      })
      if (!res.ok || !res.body) {
        let msg = res.statusText
        try { msg = (await res.json()).error ?? msg } catch { /* not JSON */ }
        throw new Error(msg)
      }
      const reader = res.body.getReader()
      const dec = new TextDecoder()
      let buf = ''
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        buf += dec.decode(value, { stream: true })
        let nl: number
        while ((nl = buf.indexOf('\n')) >= 0) {
          const line = buf.slice(0, nl).trim()
          buf = buf.slice(nl + 1)
          if (!line) continue
          const m = JSON.parse(line)
          if (m.type === 'result') setResult(m.result as Result)
          else setEvents((cur) => [...cur, m as Ev])
        }
      }
    } catch (e) {
      if ((e as Error).name !== 'AbortError') setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const chip = (id: string) =>
    id.startsWith('veh-') ? (
      <button key={id} onClick={() => onSelect(id)} className="font-mono text-[11px] text-blue underline decoration-rule underline-offset-2 hover:decoration-blue">{id}</button>
    ) : (
      <span key={id} className="font-mono text-[11px] text-faint" title={id}>{id.length > 22 ? id.slice(0, 22) + '…' : id}</span>
    )

  const r = result?.report
  return (
    <section className="flex h-full flex-col">
      <form onSubmit={(e) => { e.preventDefault(); ask(q) }} className="flex gap-2">
        <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Ask about incidents, vehicles, performance…" maxLength={2000}
          className="min-w-0 flex-1 border-b border-rule bg-transparent px-0 py-1.5 outline-none placeholder:text-faint focus:border-ink" />
        {busy ? (
          <button type="button" onClick={() => abort.current?.abort()} className="text-muted hover:text-ink">Stop</button>
        ) : (
          <button className="rounded-sm bg-ink px-3 text-paper disabled:opacity-40" disabled={!q.trim()}>Ask</button>
        )}
      </form>
      {DEMO && <p className="mt-3 text-xs text-faint">Demo: a scripted agent. It queries the simulated fleet live, but follows a fixed plan; no language model is called.</p>}
      {events.length === 0 && !result && !busy && (
        <ul className="mt-4 space-y-2 text-muted">
          {EXAMPLES.map((x) => <li key={x}><button onClick={() => { setQ(x); ask(x) }} className="text-left underline decoration-rule underline-offset-4 hover:decoration-ink hover:text-ink">{x}</button></li>)}
        </ul>
      )}
      {error && <p className="mt-3 text-hot">{error}</p>}
      <div className="mt-3 min-h-0 flex-1 space-y-3 overflow-y-auto pr-1 ">
        {events.length > 0 && (
          <ol className="space-y-1 border-l border-rule pl-3 text-xs">
            {events.map((e, i) => (
              <li key={i} className={e.type === 'warning' ? 'text-warn' : 'text-muted'}>
                {e.type === 'tool_call' && <><span className="font-medium text-ink">{e.tool}</span> <span className="font-mono text-faint">{JSON.stringify(e.args)}</span></>}
                {e.type === 'tool_result' && <span className="text-faint">↳ {e.ms} ms</span>}
                {e.type === 'thinking' && <span className="italic">{e.text}</span>}
                {e.type === 'warning' && <>⚠ {e.text}</>}
                {e.type === 'report' && <span className="text-ink">report submitted</span>}
              </li>
            ))}
            {busy && <li className="text-faint">working…</li>}
          </ol>
        )}
        {result?.error && <p className="text-hot">{result.error}{result.unstructured_answer ? `: ${result.unstructured_answer}` : ''}</p>}
        {r && (
          <article className="space-y-4 border-t border-rule pt-3">
            <p className="text-ink">{r.summary}</p>
            {r.insufficient_evidence && <p className="text-xs text-warn">The tools did not provide enough evidence for a firm conclusion.</p>}
            {r.root_causes.length > 0 && (
              <div>
                <h4 className="text-xs font-medium text-muted">Likely root cause</h4>
                {r.root_causes.map((c, i) => (
                  <div key={i} className="mt-1 text-xs">
                    <span className="text-ink">{c.hypothesis}</span> <span className="text-faint">({c.confidence} confidence)</span>
                    <div className="mt-0.5 flex flex-wrap gap-1">{c.evidence_ids.map(chip)}</div>
                  </div>
                ))}
              </div>
            )}
            {r.findings.length > 0 && (
              <div>
                <h4 className="text-xs font-medium text-muted">Findings</h4>
                <ul className="mt-1 space-y-1.5 text-xs">
                  {r.findings.map((f, i) => <li key={i}><span className="text-ink">{f.claim}</span><div className="mt-0.5 flex flex-wrap gap-1">{f.evidence_ids.map(chip)}</div></li>)}
                </ul>
              </div>
            )}
            {r.recommended_actions.length > 0 && (
              <div>
                <h4 className="text-xs font-medium text-muted">Recommended</h4>
                <ul className="mt-1 space-y-1 text-xs text-ink">
                  {r.recommended_actions.map((a, i) => <li key={i}>{a.action}{a.vehicle_id && <> {chip(a.vehicle_id)}</>}: <span className="text-muted">{a.rationale}</span></li>)}
                </ul>
              </div>
            )}
            {result.proposed_action_ids.length > 0 && <p className="text-xs text-warn">{result.proposed_action_ids.length} action(s) proposed. Review them in the Actions tab; nothing has been executed.</p>}
            <footer className="border-t border-rule pt-2 text-xs text-faint">
              grounding {Math.round(result.grounding.ratio * 100)}% ({result.grounding.supported}/{result.grounding.claims} claims cite tool evidence)
              {result.grounding.invalid_evidence_ids?.length ? <span className="text-hot"> · unverified ids: {result.grounding.invalid_evidence_ids.join(', ')}</span> : null}
              {' · '}{result.steps} steps · {(result.latency_ms / 1000).toFixed(1)}s{result.demo ? ' · scripted demo agent, no LLM call' : ` · ${result.usage.input_tokens + result.usage.output_tokens} tokens`}
              {result.injection_attempts.length > 0 && <span className="text-warn"> · {result.injection_attempts.length} suspected injection attempt(s) neutralised</span>}
            </footer>
          </article>
        )}
      </div>
    </section>
  )
}

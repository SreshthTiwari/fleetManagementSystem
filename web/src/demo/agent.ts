import { DemoEngine, DemoError, distKm } from './engine'
import { RUNBOOKS } from './runbooks'
import type { Incident } from '../types'

/**
 * A scripted stand-in for the LLM agent, used only by the static demo.
 *
 * It follows the same loop as the real assistant (tool calls, tool results, a
 * structured report with evidence ids, and a grounding check), and every tool it
 * calls runs against the live simulated fleet. But no language model is involved:
 * the plan and the wording are fixed templates chosen by keyword. The real agent's
 * measured quality is in docs/evaluation.md, not here.
 */

export interface Ev { type: string; step: number; tool?: string; args?: Record<string, unknown>; text?: string; ms?: number }
export interface Report {
  summary: string
  findings: { claim: string; evidence_ids: string[] }[]
  root_causes: { hypothesis: string; confidence: string; evidence_ids: string[] }[]
  recommended_actions: { action: string; vehicle_id?: string; rationale: string }[]
  insufficient_evidence: boolean
  confidence: string
}
export interface Result {
  report: Report | null
  grounding: { claims: number; supported: number; ratio: number; invalid_evidence_ids?: string[] }
  proposed_action_ids: string[]
  injection_attempts: string[]
  usage: { input_tokens: number; output_tokens: number }
  latency_ms: number
  steps: number
  demo?: boolean
  error?: string
}

const sleep = (ms: number, s?: AbortSignal) =>
  new Promise<void>((res, rej) => {
    const t = setTimeout(res, ms)
    s?.addEventListener('abort', () => { clearTimeout(t); rej(new DOMException('aborted', 'AbortError')) })
  })

type Topic = 'battery' | 'comms' | 'overview'
export function topicOf(q: string): Topic {
  if (/batter|drain|charge/i.test(q)) return 'battery'
  if (/isolat|platform|comm|offline|silent|lag|outage|connect/i.test(q)) return 'comms'
  return 'overview'
}

export async function demoAsk(question: string, e: DemoEngine, emit: (ev: Ev) => void, signal?: AbortSignal): Promise<Result> {
  const t0 = performance.now()
  const seen = new Set<string>() // every id a tool returned; the grounding check only accepts these
  let step = 0
  const proposed: string[] = []

  const call = async <T>(tool: string, args: Record<string, unknown>, fn: () => T, ids: (r: T) => string[]): Promise<T> => {
    step++
    emit({ type: 'tool_call', step, tool, args })
    await sleep(350 + Math.random() * 250, signal)
    const t = performance.now()
    const r = fn()
    for (const id of ids(r)) seen.add(id)
    emit({ type: 'tool_result', step, tool, ms: Math.max(1, Math.round(performance.now() - t)) })
    return r
  }
  const note = (text: string) => emit({ type: 'thinking', step, text })

  const topic = topicOf(question)
  if (!/(overview|health|attention|batter|drain|isolat|platform|comm|offline)/i.test(question))
    emit({ type: 'warning', step, text: 'Demo agent: free-form questions are answered with the fleet overview. Try one of the three examples.' })

  const summary = await call('get_fleet_summary', {}, () => e.summary(), () => ['fleet:summary'])
  const sys = e.system()
  const kind = topic === 'battery' ? 'battery_degradation' : topic === 'comms' ? 'comm_failure' : undefined
  const open = await call('list_incidents', { status: 'open', ...(kind ? { kind } : {}), limit: 20 },
    () => e.incidents.filter((i) => !kind || i.kind === kind).slice(0, 20),
    (r) => r.flatMap((i) => [i.id, i.vehicle_id]))

  const report: Report = { summary: '', findings: [], root_causes: [], recommended_actions: [], insufficient_evidence: false, confidence: 'medium' }
  const offline = summary.by_status.offline ?? 0

  if (topic === 'battery') {
    const top = await call('get_battery_health', { top_n: 5 }, () => e.drainRanking(5), (r) => r.map((x) => x.vehicle_id))
    const median = e.medianDrain()
    note(median != null ? `Median measured drain is ${median.toFixed(2)} %/km against the 0.30 model.` : 'Not enough driving yet to measure drain.')
    const out = top.filter((x) => x.ratio_to_model > 2.5)
    if (top.length === 0) {
      report.insufficient_evidence = true
      report.summary = 'No vehicle has driven a full 1.5 km measurement window yet, so there is no drain data to rank. Wait a few seconds and ask again.'
    } else if (out.length === 0) {
      report.summary = `No battery outliers: the worst measured drain is ${top[0].drain_pct_per_km.toFixed(2)} %/km (${top[0].ratio_to_model}x the model), under the 2.5x detector threshold.`
      report.findings.push({ claim: `Worst drain is ${top[0].ratio_to_model}x the model, within normal variation.`, evidence_ids: [top[0].vehicle_id] })
      report.confidence = 'high'
    } else {
      report.summary = `${out.length} vehicle${out.length > 1 ? 's' : ''} drain well above the model while the fleet median is ${median?.toFixed(2)} %/km, so this is a vehicle fault, not a fleet-wide shift.`
      for (const o of out) report.findings.push({ claim: `${o.vehicle_id} drains ${o.drain_pct_per_km.toFixed(2)} %/km, ${o.ratio_to_model}x the model.`, evidence_ids: [o.vehicle_id] })
    }
  } else if (topic === 'comms') {
    if (open.length === 0) {
      report.summary = `No communication failures are open. ${offline} vehicles are offline, and the demo pipeline has no lag. (Use "Inject fault → Comm outage" above, then ask again.)`
      report.findings.push({ claim: 'No open comm_failure incidents.', evidence_ids: ['fleet:summary'] })
      report.confidence = 'high'
    } else {
      const first = e.vehicle(open[0].vehicle_id)
      const cluster = open.filter((i) => distKm(first.lat, first.lon, e.vehicle(i.vehicle_id).lat, e.vehicle(i.vehicle_id).lon) < 3)
      const wide = open.length >= 3
      note(`${open.length} vehicles silent; ${cluster.length} of them within 3 km of ${first.id}. Pipeline lag is ${sys.consumer_lag}.`)
      report.summary = wide
        ? `${open.length} vehicles went silent together, ${cluster.length} within 3 km of each other, while the rest of the fleet reports normally and pipeline lag is ${sys.consumer_lag}. That points to an area-wide connectivity loss, not isolated vehicle faults and not a platform stall.`
        : `Only ${open.length} vehicle${open.length > 1 ? 's are' : ' is'} silent while the rest of the fleet reports, which is the signature of a vehicle-side fault.`
      for (const i of open.slice(0, 5)) report.findings.push({ claim: `${i.vehicle_id}: ${i.summary}.`, evidence_ids: [i.id, i.vehicle_id] })
    }
  }

  // Per-incident analysis shared by all topics: pull the vehicle, then the matching runbook.
  const worklist: Incident[] = topic === 'overview' ? [...open].sort((a, b) => b.severity - a.severity).slice(0, 3) : topic === 'battery' ? open.slice(0, 2) : open.slice(0, 1)
  const kbSeen = new Set<string>()
  for (const inc of worklist) {
    const v = await call('get_vehicle', { vehicle_id: inc.vehicle_id }, () => e.vehicle(inc.vehicle_id), (r) => [r.id])
    const kb = RUNBOOKS[inc.kind] ?? []
    if (kb.length && !kbSeen.has(inc.kind)) {
      kbSeen.add(inc.kind)
      await call('search_knowledge', { query: `${inc.kind.replace(/_/g, ' ')} runbook` }, () => kb, (r) => r.map((c) => c.id))
    }
    if (topic === 'overview') report.findings.push({ claim: `${inc.vehicle_id}: ${inc.summary} (severity ${inc.severity}).`, evidence_ids: [inc.id, inc.vehicle_id] })

    const aboard = v.passenger
    if (inc.kind === 'motor_overheat') {
      report.root_causes.push({ hypothesis: 'Sustained overheating, consistent with degraded cooling; diagnostic codes are not available in this demo', confidence: 'medium', evidence_ids: [inc.id, ...kb.map((c) => c.id)].slice(0, 3) })
      if (aboard) report.recommended_actions.push({ action: 'Do not cancel the trip', vehicle_id: v.id, rationale: 'Runbook: let the trip finish at reduced speed, then pull the vehicle at drop-off.' })
      else {
        report.recommended_actions.push({ action: 'return_to_depot', vehicle_id: v.id, rationale: 'Idle and hot: it must cool before returning to service.' })
        tryPropose(v.id, 'return_to_depot', 'Motor overheating while idle; runbook says cool at depot before service.')
      }
    } else if (inc.kind === 'battery_degradation') {
      const x = Number((inc.evidence as { drain_pct_per_km: number }).drain_pct_per_km) / 0.3
      report.root_causes.push({ hypothesis: x >= 6 ? 'Hardware fault (shorted cell, stuck contactor or parasitic load): drain is 6x or more the model' : 'Cell imbalance or a failing module: drain is moderately above the model', confidence: x >= 6 ? 'medium' : 'low', evidence_ids: [inc.id, ...kb.map((c) => c.id)].slice(0, 3) })
      if (aboard) report.recommended_actions.push({ action: 'Pull from service after drop-off', vehicle_id: v.id, rationale: 'A passenger is aboard, so a depot return would be refused by policy.' })
      else {
        report.recommended_actions.push({ action: 'return_to_depot', vehicle_id: v.id, rationale: 'Runbook: remove a vehicle with a hardware-grade drain from service.' })
        tryPropose(v.id, 'return_to_depot', `Battery drain ${x.toFixed(1)}x the model with no passenger aboard; remove from service per runbook.`)
      }
    } else if (inc.kind === 'comm_failure' && topic !== 'comms') {
      report.root_causes.push({ hypothesis: 'Vehicle or area connectivity loss; the vehicle cannot be reached', confidence: 'medium', evidence_ids: [inc.id, ...kb.map((c) => c.id)].slice(0, 3) })
      if (aboard) report.recommended_actions.push({ action: 'Escalate to an operator now', vehicle_id: v.id, rationale: 'Runbook: a passenger is in a vehicle that cannot be reached.' })
    }
    if (inc.kind === 'comm_failure' && topic === 'comms') {
      report.root_causes.push({ hypothesis: open.length >= 3 ? 'Area-wide connectivity loss affecting several vehicles at once' : 'Vehicle-side fault (modem, power or dead zone)', confidence: 'medium', evidence_ids: [inc.id, ...kb.map((c) => c.id)].slice(0, 3) })
      if (aboard) report.recommended_actions.push({ action: 'Escalate to an operator now', vehicle_id: v.id, rationale: 'Runbook: a passenger is in a vehicle that cannot be reached.' })
    }
  }

  function tryPropose(id: string, action: string, reason: string) {
    const dup = e.actions.some((a) => a.status === 'pending' && a.vehicle_id === id && a.action === action)
    if (!dup) {
      try { proposed.push(e.propose(id, action, reason, 'agent').id) } catch (err) { if (!(err instanceof DemoError)) throw err }
    }
  }
  if (proposed.length) emit({ type: 'tool_call', step: ++step, tool: 'propose_action', args: { count: proposed.length } })

  if (topic === 'overview') {
    const sev3 = open.filter((i) => i.severity >= 3).length
    report.summary = open.length === 0
      ? `Fleet looks healthy: ${summary.total} vehicles, average battery ${summary.avg_battery_pct.toFixed(0)}%, ${summary.by_status.charging ?? 0} charging, no open incidents.`
      : `${open.length} open incident${open.length > 1 ? 's' : ''} (${sev3} critical) across ${summary.total} vehicles. Average battery ${summary.avg_battery_pct.toFixed(0)}%, ${offline} vehicles offline.`
    if (open.length === 0) report.findings.push({ claim: `${summary.total} vehicles, ${summary.by_status.on_trip ?? 0} on trips, none flagged.`, evidence_ids: ['fleet:summary'] })
  }
  if (report.findings.length === 0) report.findings.push({ claim: `${summary.total} vehicles in the fleet.`, evidence_ids: ['fleet:summary'] })
  emit({ type: 'report', step: ++step })
  await sleep(200, signal)

  // Grounding: a claim counts as supported only if every id it cites was returned by a tool this run.
  const cites = [...report.findings, ...report.root_causes]
  const invalid = new Set<string>()
  let supported = 0
  for (const c of cites) {
    const bad = c.evidence_ids.filter((id) => !seen.has(id))
    bad.forEach((b) => invalid.add(b))
    if (bad.length === 0) supported++
  }
  return {
    report,
    grounding: { claims: cites.length, supported, ratio: cites.length ? supported / cites.length : 1, invalid_evidence_ids: [...invalid] },
    proposed_action_ids: proposed,
    injection_attempts: [],
    usage: { input_tokens: 0, output_tokens: 0 },
    latency_ms: Math.round(performance.now() - t0),
    steps: step,
    demo: true,
  }
}

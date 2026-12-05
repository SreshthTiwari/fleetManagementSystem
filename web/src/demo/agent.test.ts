import { describe, expect, it } from 'vitest'
import { demoAsk, topicOf, type Ev } from './agent'
import { DemoEngine } from './engine'

const run = (e: DemoEngine, n: number) => { for (let i = 0; i < n; i++) e.step() }
const ask = (e: DemoEngine, q: string) => { const ev: Ev[] = []; return demoAsk(q, e, (x) => ev.push(x)).then((r) => ({ r, ev })) }

describe('demo agent', () => {
  it('routes the three example questions', () => {
    expect(topicOf('Which vehicles have the worst battery drain and why?')).toBe('battery')
    expect(topicOf('Are the current incidents isolated vehicle faults or a platform problem?')).toBe('comms')
    expect(topicOf('Give me an overview of fleet health and anything that needs attention.')).toBe('overview')
  })

  it('grounds every claim in ids that its tools returned', async () => {
    const e = new DemoEngine(400, 7, false)
    e.inject('battery'); e.inject('overheat'); e.inject('comm')
    run(e, 60)
    for (const q of ['overview of fleet health', 'worst battery drain', 'isolated or platform problem']) {
      const { r, ev } = await ask(e, q)
      expect(r.report).not.toBeNull()
      expect(r.grounding.ratio).toBe(1)
      expect(r.grounding.invalid_evidence_ids).toEqual([])
      expect(ev.some((x) => x.type === 'tool_call')).toBe(true)
      expect(r.demo).toBe(true)
    }
  }, 30000)

  it('never proposes an action the policy would refuse, and only proposes as the agent', async () => {
    const e = new DemoEngine(400, 7, false)
    e.inject('battery'); e.inject('overheat')
    run(e, 60)
    await ask(e, 'overview of fleet health')
    for (const a of e.actions) {
      expect(a.requested_by).toBe('agent')
      expect(a.status).toBe('pending')
      expect(e.vehicle(a.vehicle_id).passenger).toBe(false)
    }
  }, 30000)

  it('says so when there is nothing wrong', async () => {
    const e = new DemoEngine(100, 3, false)
    run(e, 3)
    const { r } = await ask(e, 'overview of fleet health')
    expect(r.report!.summary).toMatch(/healthy/)
    expect(r.proposed_action_ids).toEqual([])
  }, 30000)
})

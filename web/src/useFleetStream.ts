import { useEffect, useRef, useState } from 'react'
import { api, getToken } from './api'
import { DEMO, getEngine } from './demo'
import { applyVehicles } from './lib'
import type { Action, Compact, Incident, Summary, SystemStats, Vehicle } from './types'

export type ConnState = 'connecting' | 'open' | 'closed'

export interface Stream {
  /** Mutable vehicle table; mutated in place, read on animation frames. */
  vehicles: React.MutableRefObject<Map<string, Vehicle>>
  /** Bumped every time the table changes, to trigger redraws. */
  tick: number
  conn: ConnState
  summary: Summary | null
  system: SystemStats | null
  incidents: Incident[]
  actions: Action[]
  history: { t: number; eps: number; p99: number; lag: number }[]
}

/**
 * Opens the fleet WebSocket and reconnects with backoff. Vehicle deltas are
 * applied to a ref (not React state) and a coarse `tick` is published at most
 * every 500 ms, so 10k+ vehicles do not cause 10k re-renders.
 */
export function useFleetStream(onIncident?: (i: Incident) => void): Stream {
  const vehicles = useRef(new Map<string, Vehicle>())
  const [tick, setTick] = useState(0)
  const [conn, setConn] = useState<ConnState>('connecting')
  const [summary, setSummary] = useState<Summary | null>(null)
  const [system, setSystem] = useState<SystemStats | null>(null)
  const [incidents, setIncidents] = useState<Incident[]>([])
  const [actions, setActions] = useState<Action[]>([])
  const [history, setHistory] = useState<Stream['history']>([])
  const cb = useRef(onIncident)
  cb.current = onIncident

  // Initial state from REST; the socket keeps it current afterwards.
  useEffect(() => {
    api.incidents().then((r) => setIncidents((cur) => [...cur, ...r.incidents.filter((i) => !cur.some((c) => c.id === i.id))])).catch(() => undefined)
    api.actions().then((r) => setActions(r.actions)).catch(() => undefined)
  }, [])

  useEffect(() => {
    let ws: WebSocket | null = null
    let stopped = false
    let retry = 500
    let pending = false
    const bump = () => {
      if (pending) return
      pending = true
      setTimeout(() => {
        pending = false
        setTick((t) => t + 1)
      }, 250)
    }

    const handle = (m: { t: string; d: unknown }) => {
      switch (m.t) {
        case 'snap':
          applyVehicles(vehicles.current, m.d as Compact[], true)
          bump()
          break
        case 'v':
          applyVehicles(vehicles.current, m.d as Compact[], false)
          bump()
          break
        case 'sum':
          setSummary(m.d as Summary)
          break
        case 'sys': {
          const s = m.d as SystemStats
          setSystem(s)
          setHistory((h) => [...h.slice(-89), { t: Date.now(), eps: s.events_per_s, p99: s.e2e_p99_ms, lag: s.consumer_lag }])
          break
        }
        case 'inc': {
          const i = m.d as Incident
          setIncidents((cur) => {
            if (i.resolved) return cur.filter((x) => !(x.vehicle_id === i.vehicle_id && x.kind === i.kind))
            if (cur.some((x) => x.id === i.id)) return cur
            return [i, ...cur].slice(0, 100)
          })
          if (!i.resolved) cb.current?.(i)
          break
        }
        case 'action': {
          const a = m.d as Action
          setActions((cur) => [a, ...cur.filter((x) => x.id !== a.id)].slice(0, 50))
          break
        }
      }
    }

    if (DEMO) {
      setConn('open')
      return getEngine().connect(handle)
    }

    const connect = () => {
      setConn('connecting')
      const proto = location.protocol === 'https:' ? 'wss' : 'ws'
      ws = new WebSocket(`${proto}://${location.host}/ws?token=${encodeURIComponent(getToken())}`)
      ws.onopen = () => {
        setConn('open')
        retry = 500
      }
      ws.onmessage = (e) => handle(JSON.parse(e.data))
      ws.onclose = () => {
        setConn('closed')
        if (!stopped) setTimeout(connect, (retry = Math.min(retry * 2, 8000)))
      }
    }
    connect()
    return () => {
      stopped = true
      ws?.close()
    }
  }, [])

  return { vehicles, tick, conn, summary, system, incidents, actions, history }
}

import { getEngine } from '../demo'
import type { FaultKind } from '../demo/engine'

/** Fault-injection links for the static demo. What is real and what is simulated is documented in the README. */
export default function DemoControls({ onMessage }: { onMessage: (m: string) => void }) {
  const inject = (k: FaultKind) => {
    try {
      onMessage(getEngine().inject(k))
    } catch (e) {
      onMessage((e as Error).message)
    }
  }
  const link = 'text-ink underline decoration-rule underline-offset-4 hover:decoration-ink'
  return (
    <div className="flex items-center gap-3 text-muted">
      <span>Inject fault</span>
      <button onClick={() => inject('battery')} className={link}>battery</button>
      <button onClick={() => inject('overheat')} className={link}>overheat</button>
      <button onClick={() => inject('comm')} className={link}>outage</button>
    </div>
  )
}

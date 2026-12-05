import { DemoEngine } from './engine'

/** True only in the static demo build (`npm run build:demo`). Dead code elsewhere is dropped by the bundler. */
export const DEMO = import.meta.env.VITE_DEMO === '1'

let engine: DemoEngine | null = null
export function getEngine(): DemoEngine {
  if (!engine) {
    engine = new DemoEngine()
    engine.start()
  }
  return engine
}

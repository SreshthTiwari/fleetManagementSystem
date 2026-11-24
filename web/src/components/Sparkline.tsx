interface Props {
  values: number[]
  color: string
  height?: number
  label: string
  format: (n: number) => string
}

/** Minimal dependency-free line chart for the system panel. */
export default function Sparkline({ values, color, height = 36, label, format }: Props) {
  const w = 160
  const max = Math.max(1, ...values)
  const pts = values.map((v, i) => `${(i / Math.max(1, values.length - 1)) * w},${height - 2 - (v / max) * (height - 4)}`).join(' ')
  const last = values.length ? values[values.length - 1] : 0
  return (
    <div>
      <div className="flex items-baseline justify-between text-xs text-slate-400">
        <span>{label}</span>
        <span className="font-mono text-sm text-slate-100">{format(last)}</span>
      </div>
      <svg viewBox={`0 0 ${w} ${height}`} className="mt-1 w-full" role="img" aria-label={`${label} history`}>
        {values.length > 1 && <polyline fill="none" stroke={color} strokeWidth="1.5" points={pts} />}
      </svg>
    </div>
  )
}

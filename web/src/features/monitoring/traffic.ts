export const windows = { '1h': 1, '6h': 6, '24h': 24 }
export type TrafficRange = keyof typeof windows

interface TrafficPoint {
  timestamp: string
  interval_ms: number
  rx_bps: number
  tx_bps: number
}

export interface TrafficHistory {
  interface: string
  range: TrafficRange
  enabled: boolean
  demo_mode: boolean
  generated_at: string
  points: TrafficPoint[]
}

export function formatRate(bps: number): string {
  const units = ['bps', 'kbps', 'Mbps', 'Gbps', 'Tbps']
  let i = 0
  while (bps >= 1000 && i < units.length - 1) {
    bps /= 1000
    i++
  }
  return `${Number(bps.toPrecision(3))} ${units[i]}`
}

// Draw each average over exactly the interval it describes. A reset or a
// missed reading starts a new stroke, even if the next average is zero.
export function trafficPlot(history: TrafficHistory) {
  const until = Date.parse(history.generated_at)
  const duration = windows[history.range] * 3_600_000
  const since = until - duration
  const scale = Math.max(1, ...history.points.map((p) => Math.max(p.rx_bps, p.tx_bps)))
  const x = (ms: number) => (Math.max(0, ms - since) / duration * 1000).toFixed(2)
  const times = history.points.map((p) => Date.parse(p.timestamp))
  function path(metric: 'rx_bps' | 'tx_bps') {
    return history.points.map((point, i) => {
      const start = times[i] - point.interval_ms
      const y = (100 - point[metric] / scale * 100).toFixed(2)
      const first = i > 0 && times[i - 1] === start ? 'V' : `M${x(start)} `
      return `${first}${y}H${x(times[i])}`
    }).join('')
  }
  return { since, until, scale, rx: path('rx_bps'), tx: path('tx_bps'), times, x }
}

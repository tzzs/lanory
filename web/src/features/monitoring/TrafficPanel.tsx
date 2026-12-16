import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button, Card, EmptyState, ErrorState, SectionHeader, Select, Skeleton } from '@/components/ui'
import { getLanguage, t } from '@/i18n'
import { api } from '@/lib/api'
import { formatTimestamp } from '@/lib/devices'
import { useUIStore } from '@/stores/ui'
import type { InterfaceStatus } from '@/types/api'
import { formatRate, trafficPlot, windows, type TrafficHistory, type TrafficRange } from './traffic'

function TrafficChart({ history }: { history: TrafficHistory }) {
  const plot = useMemo(() => trafficPlot(history), [history])
  const [selected, setSelected] = useState<number | null>(null)
  const { points } = history
  const index = selected === null ? points.length - 1 : plot.times.indexOf(selected)
  const current = index < 0 ? points.length - 1 : index
  const point = points[current]
  const clock = new Intl.DateTimeFormat(getLanguage(), { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
  const reading = t('traffic.reading', { time: formatTimestamp(point.timestamp), seconds: Math.round(point.interval_ms / 1000) })
  const rx = `${t('monitoring.rx')} ${formatRate(point.rx_bps)}`
  const tx = `${t('monitoring.tx')} ${formatRate(point.tx_bps)}`

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-baseline gap-x-5 gap-y-1 text-xs tabular-nums">
        <span className="flex items-center gap-2 font-medium"><span className="w-5 border-t-2 border-accent" />{rx}</span>
        <span className="flex items-center gap-2 font-medium"><span className="w-5 border-t-2 border-dashed border-success" />{tx}</span>
        <span className="text-muted">{reading}</span>
      </div>
      <div className="grid grid-cols-[auto_1fr] gap-x-3 text-[11px] tabular-nums text-muted">
        <div className="flex flex-col justify-between text-right">
          <span>{formatRate(plot.scale)}</span>
          <span>{formatRate(plot.scale / 2)}</span>
          <span>0</span>
        </div>
        <div
          role="slider"
          tabIndex={0}
          aria-label={t('traffic.inspect')}
          aria-valuemin={1}
          aria-valuemax={points.length}
          aria-valuenow={current + 1}
          aria-valuetext={`${reading} · ${rx} · ${tx}`}
          className="cursor-crosshair py-2 focus-visible:outline-accent"
          onKeyDown={(event) => {
            const positions: Record<string, number> = {
              ArrowLeft: current - 1, ArrowDown: current - 1, ArrowRight: current + 1, ArrowUp: current + 1,
              Home: 0, End: points.length - 1,
            }
            if (!Object.hasOwn(positions, event.key)) return
            event.preventDefault()
            setSelected(plot.times[Math.max(0, Math.min(points.length - 1, positions[event.key]))])
          }}
          onPointerMove={(event) => {
            const rect = event.currentTarget.getBoundingClientRect()
            const time = plot.since + (event.clientX - rect.left) / rect.width * (plot.until - plot.since)
            const sample = plot.times.findIndex((ms) => ms >= time)
            if (sample < 0 || time < plot.times[sample] - points[sample].interval_ms) setSelected(null)
            else setSelected(plot.times[sample])
          }}
          onPointerLeave={() => setSelected(null)}
          onBlur={() => setSelected(null)}
        >
          <svg viewBox="0 0 1000 100" preserveAspectRatio="none" className="h-32 w-full overflow-visible" aria-hidden="true">
            <path d="M0 0H1000M0 50H1000M0 100H1000" stroke="var(--border)" vectorEffect="non-scaling-stroke" />
            <g fill="none" strokeWidth="2" strokeLinejoin="round" strokeLinecap="round">
              <path d={plot.rx} stroke="var(--accent)" vectorEffect="non-scaling-stroke" />
              <path d={plot.tx} stroke="var(--success)" strokeDasharray="5 5" vectorEffect="non-scaling-stroke" />
            </g>
            <path d={`M${plot.x(plot.times[current])} 0V100`} stroke="var(--muted)" vectorEffect="non-scaling-stroke" />
          </svg>
        </div>
        <div className="col-start-2 flex justify-between">
          {[plot.since, (plot.since + plot.until) / 2, plot.until].map((ms) => <span key={ms}>{clock.format(ms)}</span>)}
        </div>
      </div>
      <p className="text-[11px] text-muted">{t('traffic.legend', { port: history.interface })}</p>
    </div>
  )
}

export function TrafficPanel({ interfaces }: { interfaces: InterfaceStatus[] }) {
  const demo = useUIStore((s) => s.demoMode)
  const [selection, setSelection] = useState('')
  const [range, setRange] = useState<TrafficRange>('1h')
  const ports = [...new Set(interfaces.map((s) => s.interface.name))]
  const port = ports.includes(selection) ? selection : interfaces.find((s) => s.role === 'wan')?.interface.name ?? ports[0]
  const { data, isError, refetch } = useQuery({
    queryKey: ['monitoring', 'traffic', port, range, demo],
    queryFn: ({ signal }) => api.monitoringTraffic({ interface: port, range }, signal),
    refetchInterval: 60_000,
    staleTime: 30_000,
    enabled: !demo && Boolean(port),
  })

  return (
    <section>
      <SectionHeader title={t('traffic.title')} className="mb-2" />
      <Card className="space-y-3 p-4">
        {demo || data?.demo_mode ? (
          <p className="text-xs text-muted">{t('traffic.demo')}</p>
        ) : (
          <>
            <div className="flex flex-wrap gap-2">
              <Select aria-label={t('traffic.port')} value={port} onChange={(e) => setSelection(e.target.value)} className="w-auto max-w-full font-mono">
                {ports.map((name) => <option key={name}>{name}</option>)}
              </Select>
              <Select aria-label={t('traffic.range')} value={range} onChange={(e) => setRange(e.target.value as TrafficRange)} className="w-auto">
                {Object.keys(windows).map((key) => <option key={key} value={key}>{t(`traffic.${key}`)}</option>)}
              </Select>
            </div>
            {data && !data.enabled ? <p className="text-xs text-muted">{t('traffic.disabled')}</p> : null}
            {isError ? (
              <ErrorState title={t('traffic.error')} action={<Button size="sm" onClick={() => void refetch()}>{t('app.retry')}</Button>} />
            ) : !data ? (
              <Skeleton className="h-32" />
            ) : data.points.length === 0 ? (
              <EmptyState className="py-4" title={t('traffic.empty')} description={data.enabled ? t('traffic.wait') : undefined} />
            ) : (
              <TrafficChart key={`${port}-${range}`} history={data} />
            )}
          </>
        )}
      </Card>
    </section>
  )
}

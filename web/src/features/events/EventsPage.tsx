import { useState } from 'react'
import { Link } from 'react-router-dom'
import { t } from '@/i18n'
import { useEvents } from '@/hooks/useApi'
import { Card, Button, Select, Input, Badge, Skeleton, EmptyState, ErrorState, Table, THead, TBody, TR, TH, TD, PageHeader } from '@/components/ui'
import { formatRelativeTime, formatTimestamp } from '@/lib/devices'
import { eventChange, eventLabel, eventMessage } from '@/lib/events'
import type { EventType } from '@/types/api'

const EVENT_TYPES: EventType[] = [
  'device.online',
  'device.offline',
  'device.discovered',
  'device.removed',
  'device.updated',
  'device.ip_changed',
  'device.mac_changed',
  'link.up',
  'link.down',
  'speed.changed',
  'topology.changed',
  'probe.completed',
  'discovery.started',
  'discovery.completed',
  'device.merged',
  'device.hidden',
]

const PAGE_SIZE = 100

export function EventsPage() {
  const [type, setType] = useState('')
  const [since, setSince] = useState('')
  const [filters, setFilters] = useState({ query: '', deviceId: '' })
  const [offset, setOffset] = useState(0)

  const { data, isLoading, isError, error, refetch, isPlaceholderData } = useEvents({
    type: type || undefined,
    device_id: filters.deviceId || undefined,
    query: filters.query || undefined,
    since: since ? new Date(since).toISOString() : undefined,
    limit: PAGE_SIZE,
    offset,
  })

  const total = data?.total ?? 0
  const last = offset + (data?.events.length ?? 0)

  return (
    <div className="space-y-4 p-6">
      <PageHeader
        title={t('events.title')}
        description={t('events.total', { count: total })}
        actions={
          <Button size="sm" variant="ghost" onClick={() => void refetch()}>
            {t('app.refresh')}
          </Button>
        }
      />

      <Card className="p-3">
        <form className="flex flex-wrap items-center gap-2" onSubmit={(event) => {
          event.preventDefault()
          const fields = new FormData(event.currentTarget)
          setFilters({ query: String(fields.get('query') ?? '').trim(), deviceId: String(fields.get('device') ?? '').trim() })
          setOffset(0)
        }}>
          <Select
            className="w-auto min-w-[150px]"
            value={type}
            onChange={(e) => { setType(e.target.value); setOffset(0) }}
            aria-label={t('events.filter_type')}
          >
            <option value="">{t('events.filter_type')}</option>
            {EVENT_TYPES.map((eventType) => (
              <option key={eventType} value={eventType}>
                {t(`event.${eventType}`)}
              </option>
            ))}
          </Select>

          <Input
            className="w-auto min-w-[200px]"
            placeholder={t('events.device_id')}
            name="device"
            aria-label={t('events.device_id')}
          />

          <Input
            className="w-auto min-w-[180px]"
            type="datetime-local"
            value={since}
            onChange={(e) => { setSince(e.target.value); setOffset(0) }}
            aria-label={t('events.filter_since')}
          />

          <Input
            className="min-w-[200px] flex-1"
            placeholder={t('events.search_records')}
            name="query"
            aria-label={t('events.search_records')}
          />
          <Button type="submit">{t('app.search')}</Button>
        </form>
      </Card>

      <Card className="overflow-hidden">
        {isLoading || isPlaceholderData ? (
          <div className="space-y-2 p-4">
            {Array.from({ length: 10 }).map((_, i) => (
              <Skeleton key={i} className="h-9" />
            ))}
          </div>
        ) : isError ? (
          <ErrorState
            title={t('app.error')}
            description={error instanceof Error ? error.message : undefined}
            action={
              <Button variant="primary" onClick={() => void refetch()}>
                {t('app.retry')}
              </Button>
            }
          />
        ) : !data || data.events.length === 0 ? (
          <EmptyState title={t('events.empty')} action={offset > 0 ? (
            <Button size="sm" onClick={() => setOffset(offset - PAGE_SIZE)}>{t('events.prev')}</Button>
          ) : undefined} />
        ) : (
          <>
            <Table>
              <THead>
                <TR className="hover:bg-transparent">
                  <TH className="w-44">{t('events.col_time')}</TH>
                  <TH className="w-40">{t('events.col_type')}</TH>
                  <TH className="w-48">{t('events.col_device')}</TH>
                  <TH>{t('events.col_message')}</TH>
                </TR>
              </THead>
              <TBody>
                {data.events.map((event) => (
                  <TR key={event.id}>
                    <TD className="text-xs text-muted" title={formatTimestamp(event.timestamp)}>
                      {formatRelativeTime(event.timestamp)}
                    </TD>
                    <TD>
                      <Badge>{eventLabel(event)}</Badge>
                    </TD>
                    <TD className="text-xs">
                      {event.device_id ? (
                        <Link to={`/devices/${event.device_id}`} className="font-mono text-accent hover:underline">
                          {event.device_id}
                        </Link>
                      ) : (
                        '—'
                      )}
                    </TD>
                    <TD className="text-xs">
                      {eventMessage(event)}
                      {event.old_value && event.new_value ? (
                        <span className="ml-1.5 font-mono text-muted">
                          {eventChange(event)}
                        </span>
                      ) : null}
                    </TD>
                  </TR>
                ))}
              </TBody>
            </Table>

            {offset > 0 || total > last ? (
              <div className="flex flex-wrap items-center justify-center gap-2 border-t border-border p-3">
                <Button size="sm" disabled={offset === 0} onClick={() => setOffset(offset - PAGE_SIZE)}>{t('events.prev')}</Button>
                <span className="text-xs text-muted">{t('events.page', { first: offset + 1, last, count: total })}</span>
                <Button size="sm" disabled={last >= total} onClick={() => setOffset(offset + PAGE_SIZE)}>{t('events.next')}</Button>
              </div>
            ) : null}
          </>
        )}
      </Card>
    </div>
  )
}

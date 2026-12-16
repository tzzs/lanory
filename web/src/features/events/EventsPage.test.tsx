import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { expect, it, vi } from 'vitest'
import { t } from '@/i18n'
import { EventsPage } from './EventsPage'

const useEventsMock = vi.hoisted(() => vi.fn())
vi.mock('@/hooks/useApi', () => ({ useEvents: useEventsMock }))

it('pages beyond the store limit and applies search, device and local time filters', () => {
  useEventsMock.mockReturnValue({ data: {
    events: [{ id: 'one', event_type: 'device.updated', message: 'recorded text', timestamp: '2026-01-01T00:00:00Z' }],
    total: 720,
  } })
  render(<MemoryRouter><EventsPage /></MemoryRouter>)
  for (let i = 0; i < 6; i++) fireEvent.click(screen.getByRole('button', { name: t('events.next') }))
  expect(useEventsMock).toHaveBeenLastCalledWith(expect.objectContaining({ limit: 100, offset: 600 }))
  fireEvent.change(screen.getByLabelText(t('events.search_records')), { target: { value: ' recorded ' } })
  fireEvent.change(screen.getByLabelText(t('events.device_id')), { target: { value: 'router' } })
  fireEvent.click(screen.getByRole('button', { name: t('app.search') }))
  expect(useEventsMock).toHaveBeenLastCalledWith(expect.objectContaining({ query: 'recorded', device_id: 'router', offset: 0 }))
  const local = '2026-01-03T08:33'
  const input = screen.getByLabelText(t('events.filter_since'))
  fireEvent.change(input, { target: { value: local } })
  expect(input).toHaveValue(local)
  expect(useEventsMock).toHaveBeenLastCalledWith(expect.objectContaining({ since: new Date(local).toISOString() }))
})

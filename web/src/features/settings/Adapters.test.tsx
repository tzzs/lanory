import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, expect, it, vi } from 'vitest'
import { t } from '@/i18n'
import { setSessionToken } from '@/lib/api'
import { useUIStore } from '@/stores/ui'
import { Adapters } from './Adapters'

afterEach(() => {
  vi.unstubAllGlobals()
  setSessionToken(null)
  useUIStore.getState().selectDevice(null)
})

function openPanel() {
  const query = new QueryClient()
  render(
    <MemoryRouter>
      <QueryClientProvider client={query}>
        <Adapters demo={false} />
      </QueryClientProvider>
    </MemoryRouter>,
  )
  fireEvent.click(screen.getByRole('button', { name: t('adapters.open') }))
  return query
}

it('keeps exports separate from settings and links a unique MAC to the topology inspector', async () => {
  const report = {
    vendor: 'tplink',
    requests: 0,
    checked_at: '2026-10-24T00:00:00Z',
    outcome: 'snapshot',
    capabilities: ['clients'],
    clients: [{ mac: '02:11:22:33:44:b7', device_id: 'dev-win', device_name: 'Desktop' }],
  }
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ vendors: ['tplink'], reports: [] }))
    .mockResolvedValueOnce(Response.json(report))
    .mockResolvedValueOnce(Response.json({ vendors: ['tplink'], reports: [report] }))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
    .mockResolvedValueOnce(Response.json({ vendors: ['tplink'], reports: [] }))
  vi.stubGlobal('fetch', fetch)
  setSessionToken('session')
  openPanel()
  const input = await screen.findByLabelText(t('adapters.snapshot'))
  const snapshot = 'Client Name,Client MAC\nclient-desktop,02-11-22-33-44-b7'
  fireEvent.change(input, { target: { value: snapshot } })
  fireEvent.click(screen.getByRole('button', { name: t('adapters.compare') }))
  const device = await screen.findByRole('link', { name: 'Desktop' })
  expect(device).toHaveAttribute('href', '/topology')
  expect(fetch.mock.calls[1][0]).toBe('/api/v1/adapters/read')
  const init = fetch.mock.calls[1][1]
  expect(init.headers.Authorization).toBe('Bearer session')
  expect(init.headers['X-Requested-With']).toBe('XMLHttpRequest')
  expect(JSON.parse(init.body)).toEqual({ vendor: 'tplink', snapshot })
  expect(input).toHaveValue('')
  fireEvent.click(device)
  expect(useUIStore.getState().selectedDeviceId).toBe('dev-win')
  fireEvent.click(screen.getByRole('button', { name: t('adapters.clear') }))
  await waitFor(() => expect(screen.queryByText('Desktop')).not.toBeInTheDocument())
  expect(fetch.mock.calls[3][0]).toBe('/api/v1/adapters/tplink')
  expect(fetch.mock.calls[3][1].method).toBe('DELETE')
})

it('does not retry or cache a rejected credential', async () => {
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ vendors: ['tplink', 'xiaomi'], reports: [] }))
    .mockResolvedValueOnce(Response.json({ error: 'invalid' }, { status: 400 }))
  vi.stubGlobal('fetch', fetch)
  vi.stubGlobal('isSecureContext', true)
  setSessionToken('session')
  const query = openPanel()
  fireEvent.change(await screen.findByLabelText(t('adapters.vendor')), { target: { value: 'xiaomi' } })
  fireEvent.change(screen.getByLabelText(t('adapters.address')), { target: { value: '192.168.100.2' } })
  const input = screen.getByLabelText(t('adapters.token'))
  fireEvent.change(input, { target: { value: 'test-only-secret' } })
  fireEvent.click(screen.getByRole('button', { name: t('adapters.read') }))
  await screen.findByRole('alert')
  expect(input).toHaveValue('')
  expect(fetch).toHaveBeenCalledTimes(2)
  expect(fetch.mock.calls[1][1].redirect).toBe('error')
  expect(query.getMutationCache().getAll()).toHaveLength(0)
  expect(JSON.stringify(query.getQueriesData({}))).not.toContain('test-only-secret')
  expect(JSON.stringify(localStorage)).not.toContain('test-only-secret')
})

it('requires explicit selection and a secure context before accepting export tokens', async () => {
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ vendors: ['tplink'], reports: [] }))
  vi.stubGlobal('fetch', fetch)
  vi.stubGlobal('isSecureContext', false)
  setSessionToken('session')
  openPanel()
  const choice = await screen.findByLabelText(t('adapters.fetchExport'))
  expect(screen.queryByLabelText(t('adapters.exportToken'))).not.toBeInTheDocument()
  fireEvent.click(choice)
  expect(screen.getByText(t('adapters.secure'))).toBeInTheDocument()
  expect(screen.queryByLabelText(t('adapters.exportToken'))).not.toBeInTheDocument()
  expect(fetch).toHaveBeenCalledTimes(1)
})

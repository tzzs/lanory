import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, expect, it, vi } from 'vitest'
import { t } from '@/i18n'
import { setSessionToken } from '@/lib/api'
import { Adapters } from './Adapters'

afterEach(() => {
  vi.unstubAllGlobals()
  setSessionToken(null)
})

it('submits one Omada site and discards the token before showing a partial report', async () => {
  const report = {
    vendor: 'omada', requests: 1, checked_at: '2026-10-24T00:00:00Z', outcome: 'read',
    capabilities: ['clients'], clients: [{ mac: '02:11:22:33:44:b7' }], truncated: true,
  }
  const vendors = ['tplink', 'omada']
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ vendors, reports: [] }))
    .mockResolvedValueOnce(Response.json(report))
    .mockResolvedValueOnce(Response.json({ vendors, reports: [report] }))
  vi.stubGlobal('fetch', fetch)
  vi.stubGlobal('isSecureContext', true)
  setSessionToken('lanory-session')
  const query = new QueryClient()
  render(
    <MemoryRouter>
      <QueryClientProvider client={query}>
        <Adapters demo={false} />
      </QueryClientProvider>
    </MemoryRouter>,
  )
  fireEvent.click(screen.getByRole('button', { name: t('adapters.open') }))
  expect(await screen.findByRole('option', { name: /TP-Link Omada/ })).toHaveValue('omada')
  fireEvent.change(screen.getByLabelText(t('adapters.vendor')), { target: { value: 'omada' } })
  expect(screen.queryByLabelText(t('adapters.snapshot'))).not.toBeInTheDocument()
  const secret = screen.getByLabelText(t('adapters.omadaToken'))
  expect(secret).toHaveAttribute('type', 'password')
  fireEvent.change(screen.getByLabelText(t('adapters.address')), { target: { value: '192.168.20.5' } })
  fireEvent.change(screen.getByLabelText(t('adapters.omadaController')), { target: { value: 'controller-1' } })
  fireEvent.change(secret, { target: { value: 'test-only-omada-token' } })
  const site = screen.getByLabelText(t('adapters.omadaSite'))
  const submit = screen.getByRole('button', { name: t('adapters.read') })
  fireEvent.change(site, { target: { value: '../bad' } })
  fireEvent.click(submit)
  expect(fetch).toHaveBeenCalledTimes(1)
  fireEvent.change(site, { target: { value: 'site_1' } })
  fireEvent.click(submit)
  expect(secret).toHaveValue('')
  await screen.findByText(t('adapters.truncated'))
  expect(fetch).toHaveBeenCalledTimes(3)
  const [path, options] = fetch.mock.calls[1]
  expect(path).toBe('/api/v1/adapters/read')
  expect(options).toMatchObject({ method: 'POST', redirect: 'error', cache: 'no-store' })
  expect(options.headers.Authorization).toBe('Bearer lanory-session')
  expect(JSON.parse(options.body)).toEqual({
    vendor: 'omada', address: '192.168.20.5', controller_id: 'controller-1',
    site_id: 'site_1', secret: 'test-only-omada-token',
  })
  expect(query.getMutationCache().getAll()).toHaveLength(0)
  expect(JSON.stringify(query.getQueriesData({}))).not.toContain('test-only-omada-token')
  expect(JSON.stringify(localStorage)).not.toContain('test-only-omada-token')
})

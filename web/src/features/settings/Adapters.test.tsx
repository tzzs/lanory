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

it('keeps both SNMPv3 passphrases out of caches and clears both before the response', async () => {
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ vendors: ['tplink', 'snmp', 'snmpv3'], reports: [] }))
    .mockResolvedValueOnce(Response.json({ error: 'invalid' }, { status: 400 }))
  vi.stubGlobal('fetch', fetch)
  vi.stubGlobal('isSecureContext', true)
  setSessionToken('session')
  const query = openPanel()
  const vendor = await screen.findByLabelText(t('adapters.vendor'))
  fireEvent.change(vendor, { target: { value: 'snmp' } })
  expect(screen.getByLabelText(t('adapters.snapshot'))).toBeInTheDocument()
  fireEvent.change(vendor, { target: { value: 'snmpv3' } })
  expect(screen.queryByLabelText(t('adapters.snapshot'))).not.toBeInTheDocument()
  const auth = screen.getByLabelText(t('adapters.authPassphrase'))
  const privacy = screen.getByLabelText(t('adapters.privacyPassphrase'))
  fireEvent.change(screen.getByLabelText(t('adapters.address')), { target: { value: '192.168.100.2' } })
  fireEvent.change(screen.getByLabelText(t('adapters.user')), { target: { value: 'reader' } })
  fireEvent.change(auth, { target: { value: 'test-only-auth' } })
  fireEvent.change(privacy, { target: { value: 'test-only-privacy' } })
  fireEvent.click(screen.getByRole('button', { name: t('adapters.read') }))
  expect(auth).toHaveValue('')
  expect(privacy).toHaveValue('')
  await screen.findByRole('alert')
  expect(fetch).toHaveBeenCalledTimes(2)
  expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({
    vendor: 'snmpv3', address: '192.168.100.2', username: 'reader',
    secret: 'test-only-auth', privacy_secret: 'test-only-privacy',
  })
  expect(query.getMutationCache().getAll()).toHaveLength(0)
  expect(JSON.stringify(query.getQueriesData({}))).not.toContain('test-only-')
  expect(JSON.stringify(localStorage)).not.toContain('test-only-')
})

it('hides direct SNMPv3 credentials outside a secure context', async () => {
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ vendors: ['tplink', 'snmpv3'], reports: [] }))
  vi.stubGlobal('fetch', fetch)
  vi.stubGlobal('isSecureContext', false)
  setSessionToken('session')
  openPanel()
  fireEvent.change(await screen.findByLabelText(t('adapters.vendor')), { target: { value: 'snmpv3' } })
  expect(screen.getByText(t('adapters.secure'))).toBeInTheDocument()
  expect(screen.queryByLabelText(t('adapters.authPassphrase'))).not.toBeInTheDocument()
  expect(screen.queryByLabelText(t('adapters.privacyPassphrase'))).not.toBeInTheDocument()
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('checks SNMPv3 field lengths in UTF-8 bytes before sending', async () => {
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ vendors: ['tplink', 'snmpv3'], reports: [] }))
    .mockResolvedValueOnce(Response.json({ error: 'invalid' }, { status: 400 }))
  vi.stubGlobal('fetch', fetch)
  vi.stubGlobal('isSecureContext', true)
  setSessionToken('session')
  openPanel()
  fireEvent.change(await screen.findByLabelText(t('adapters.vendor')), { target: { value: 'snmpv3' } })
  fireEvent.change(screen.getByLabelText(t('adapters.address')), { target: { value: '192.168.1.10' } })
  function submit(username: string, secret: string, privacy: string) {
    fireEvent.change(screen.getByLabelText(t('adapters.user')), { target: { value: username } })
    fireEvent.change(screen.getByLabelText(t('adapters.authPassphrase')), { target: { value: secret } })
    fireEvent.change(screen.getByLabelText(t('adapters.privacyPassphrase')), { target: { value: privacy } })
    fireEvent.click(screen.getByRole('button', { name: t('adapters.read') }))
  }
  submit('测'.repeat(11), '测试甲', '测试乙')
  submit('用户', '太短', '测试乙')
  submit('用户', '测试甲', '测'.repeat(43))
  expect(screen.getByRole('alert')).toHaveTextContent(t('adapters.snmpv3Lengths'))
  expect(fetch).toHaveBeenCalledTimes(1)
  submit('用户', '测试甲', '测试乙')
  await screen.findByText(t('adapters.invalidLive'))
  expect(fetch).toHaveBeenCalledTimes(2)
})

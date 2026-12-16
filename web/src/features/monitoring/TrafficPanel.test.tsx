import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { t } from '@/i18n'
import { useUIStore } from '@/stores/ui'
import { api } from '@/lib/api'
import type { InterfaceStatus } from '@/types/api'
import { TrafficPanel } from './TrafficPanel'
import { trafficPlot, type TrafficHistory } from './traffic'

const history: TrafficHistory = {
  interface: 'eth1', range: '1h', enabled: true, demo_mode: false, generated_at: '2026-01-01T12:00:00Z',
  points: [
    { timestamp: '2026-01-01T11:15:00Z', interval_ms: 60000, rx_bps: 0, tx_bps: 4000 },
    { timestamp: '2026-01-01T11:16:00Z', interval_ms: 60000, rx_bps: 2000, tx_bps: 2000 },
    { timestamp: '2026-01-01T11:30:00Z', interval_ms: 60000, rx_bps: 4_000_000, tx_bps: 3000 },
  ],
}

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } })
  const interfaces = [{ role: 'lan', interface: { name: 'eth2' } }, { role: 'wan', interface: { name: 'eth1' } }] as InterfaceStatus[]
  return render(<QueryClientProvider client={client}><TrafficPanel interfaces={interfaces} /></QueryClientProvider>)
}

afterEach(() => {
  vi.restoreAllMocks()
  useUIStore.getState().setDemoMode(false)
})

it('positions interval averages in real time and breaks both paths across gaps', () => {
  const plot = trafficPlot(history)
  expect(plot.rx.match(/M/g)).toHaveLength(2)
  expect(plot.tx.match(/M/g)).toHaveLength(2)
  expect(plot.rx).toContain('100.00H250.00')
  expect(plot.rx).toContain('0.00H500.00')
})

it('selects WAN, supports keyboard inspection and requests only the selected port and range', async () => {
  const request = vi.spyOn(api, 'monitoringTraffic').mockResolvedValueOnce(history).mockResolvedValue({ ...history, points: [] })
  renderPanel()
  const slider = await screen.findByRole('slider')
  expect(slider.getAttribute('aria-valuetext')).toContain('4 Mbps')
  fireEvent.keyDown(slider, { key: 'Home' })
  expect(slider.getAttribute('aria-valuetext')).toContain('0 bps')
  fireEvent.keyDown(slider, { key: 'ArrowRight' })
  expect(slider.getAttribute('aria-valuetext')).toContain('2 kbps')
  fireEvent.change(screen.getByLabelText(t('traffic.range')), { target: { value: '24h' } })
  expect(await screen.findByText(t('traffic.empty'))).toBeTruthy()
  fireEvent.change(screen.getByLabelText(t('traffic.port')), { target: { value: 'eth2' } })
  expect(request.mock.calls.map(([q]) => q)).toEqual([
    { interface: 'eth1', range: '1h' }, { interface: 'eth1', range: '24h' }, { interface: 'eth2', range: '24h' },
  ])
  expect(screen.queryByRole('slider')).toBeNull()
})

it('retries errors and distinguishes disabled monitoring from a pending first sample', async () => {
  vi.spyOn(api, 'monitoringTraffic').mockRejectedValueOnce(new Error()).mockResolvedValue({ ...history, points: [], enabled: false })
  renderPanel()
  fireEvent.click(await screen.findByRole('button', { name: t('app.retry') }))
  expect(await screen.findByText(t('traffic.disabled'))).toBeTruthy()
  expect(screen.queryByText(t('traffic.wait'))).toBeNull()
})

it('does not query the live history in demo mode', () => {
  useUIStore.getState().setDemoMode(true)
  const request = vi.spyOn(api, 'monitoringTraffic')
  renderPanel()
  expect(screen.getByText(t('traffic.demo'))).toBeTruthy()
  expect(request).not.toHaveBeenCalled()
})

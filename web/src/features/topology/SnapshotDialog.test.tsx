import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { t } from '@/i18n'
import { SnapshotDialog } from './SnapshotDialog'

afterEach(() => vi.unstubAllGlobals())

it('keeps a remote site separate and flags stale edges instead of showing their old confidence', async () => {
  const generated = '2026-01-01T12:00:00Z'
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json([{ name: 'lab', received_at: generated }]))
    .mockResolvedValueOnce(Response.json({
      generated_at: generated,
      nodes: [{ id: '1', name: 'Desk' }, { id: '2', name: 'Switch' }],
      edges: [{ source: '1', target: '2', source_port: 'eth2', kind: 'physical_link',
        evidence: 'lldp', confidence: 0.95, status: 'unverified', unverified: true }],
    }))
  vi.stubGlobal('fetch', fetch)
  render(<QueryClientProvider client={new QueryClient()}><SnapshotDialog /></QueryClientProvider>)
  fireEvent.click(screen.getByRole('button', { name: t('snap.title') }))
  fireEvent.click(screen.getByRole('button', { name: t('snap.agents') }))
  fireEvent.click(await screen.findByRole('button', { name: 'lab' }))
  expect(await screen.findByText(t('topology.unverified'))).toBeInTheDocument()
  expect(screen.getByText(/Desk eth2/)).toBeInTheDocument()
  expect(screen.queryByText(/95%/)).toBeNull()
  expect(fetch.mock.calls.map(([path]) => path)).toEqual(['/api/v1/topology/agents', '/api/v1/topology/agents/lab'])
})

import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { t } from '@/i18n'
import { SettingsPage } from './SettingsPage'

const { mutate, data } = vi.hoisted(() => ({
  mutate: vi.fn(),
  data: {
    settings: {
      'discovery.interval': '10m',
      'monitoring.enabled': 'true',
      'server.host': '127.0.0.1',
      'auth.enabled': 'true',
      'database.schema_version': '7',
      demo_mode: '1',
    },
  },
}))

vi.mock('@/hooks/useApi', () => ({
  useSettings: () => ({ data }),
  useDiscoveryStatus: () => ({}),
  useHealth: () => ({}),
  usePatchSettings: () => ({ mutate }),
}))

it('sends only changed settings and leaves server authentication read-only', () => {
  render(<SettingsPage />)
  fireEvent.change(screen.getByLabelText(t('settings.discovery_interval')), { target: { value: '15m' } })
  fireEvent.click(screen.getByRole('button', { name: t('app.save') }))
  expect(mutate).toHaveBeenCalledWith({ 'discovery.interval': '15m' })
  expect(screen.getByLabelText(t('settings.auth_token'))).toBeDisabled()
})

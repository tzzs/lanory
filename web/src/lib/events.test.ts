import { describe, expect, it } from 'vitest'
import { setLanguage } from '@/i18n'
import { eventChange, eventLabel, eventMessage, eventTransition, eventValueLabel } from '@/lib/events'
import type { NetworkEvent } from '@/types/api'

/**
 * An event's old and new values are the raw tokens the backend stores. The
 * wording belongs to the frontend, so these tests pin the mapping: a value
 * that is not a known token must survive untouched.
 */
describe('eventValueLabel', () => {
  it('renders a device state in the current language', () => {
    setLanguage('zh-CN')
    expect(eventValueLabel('device.offline', 'offline')).toBe('离线')
    expect(eventValueLabel('device.online', 'online')).toBe('在线')
  })

  it('renders a carrier state in the current language', () => {
    setLanguage('zh-CN')
    expect(eventValueLabel('link.down', 'down')).toBe('已断开')
    expect(eventValueLabel('link.up', 'up')).toBe('已连接')
  })

  it('keeps the unit of a speed change', () => {
    setLanguage('zh-CN')
    expect(eventValueLabel('speed.changed', '1000')).toBe('1000 Mbps')
  })

  it('leaves a value that is not a token alone', () => {
    setLanguage('zh-CN')
    expect(eventValueLabel('device.ip_changed', '192.168.100.150')).toBe('192.168.100.150')
    expect(eventValueLabel('device.discovered', 'up')).toBe('up')
  })

  it('does not translate free values on a generic device update', () => {
    setLanguage('zh-CN')
    expect(eventValueLabel('device.updated', 'up')).toBe('up')
    expect(eventTransition('device.updated', 'online', 'offline')).toBe('online → offline')
  })
})

describe('eventTransition', () => {
  it('renders both ends of a transition', () => {
    setLanguage('zh-CN')
    expect(eventTransition('link.down', 'up', 'down')).toBe('已连接 → 已断开')
  })

  it('is empty when the event has no transition', () => {
    setLanguage('zh-CN')
    expect(eventTransition('device.discovered', '', '')).toBe('')
    expect(eventTransition('device.discovered', 'up', '')).toBe('')
  })
})

describe('localized event history', () => {
  const event: NetworkEvent = {
    id: 'watch', event_type: 'device.offline', old_value: 'online', new_value: 'sleeping',
    message: '3 consecutive failed probes', evidence: 'demo dataset', timestamp: '2026-01-01T00:00:00Z',
  }

  it('uses the resulting state, including sleeping samples in older datasets', () => {
    setLanguage('zh-CN')
    expect(eventLabel(event)).toBe('设备休眠')
    expect(eventMessage(event)).toBe('连续 3 次探测未收到响应')
    expect(eventMessage({ ...event, evidence: '' })).toBe(event.message)
    setLanguage('en')
    expect(eventLabel(event)).toBe('Device sleeping')
    expect(eventMessage(event)).toBe('No response to 3 consecutive probes')
  })

  it('translates structured probe updates but preserves unstructured device values', () => {
    setLanguage('zh-CN')
    const updated: NetworkEvent = {
      ...event, event_type: 'device.updated', evidence: '', reason_code: { code: 'probe.awaiting_first' },
    }
    expect(eventMessage(updated)).toBe('等待首次探测')
    expect(eventChange(updated)).toBe('在线 → 休眠')
    expect(eventChange({ ...updated, reason_code: undefined })).toBe('online → sleeping')
  })
})

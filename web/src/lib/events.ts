import { stateTokenLabel, t, translateReason } from '@/i18n'
import type { EventType, NetworkEvent } from '@/types/api'

/**
 * Renders the old or new value of an event in the user's language.
 *
 * The backend stores the raw token ("online", "up") because that is what the
 * state machine and the kernel report; the wording belongs to the frontend.
 *
 * An event's values are only meaningful together with its type: a device
 * event carries device states, a link event carries carrier states, and a
 * speed event carries a number of megabits per second. A value that is none
 * of those - an IP address, a MAC - is shown as it is.
 */
export function eventValueLabel(eventType: EventType | string, value: string): string {
  if (!value) return value
  switch (eventType) {
    case 'device.online':
    case 'device.offline':
      return stateTokenLabel(value)
    case 'link.up':
    case 'link.down':
      return stateTokenLabel(value)
    case 'speed.changed':
      return `${value} Mbps`
    default:
      return value
  }
}

/**
 * Renders the "old -> new" transition of an event, or an empty string when
 * the event has no transition to show.
 */
export function eventTransition(eventType: EventType | string, oldValue?: string, newValue?: string): string {
  if (!oldValue || !newValue) return ''
  return `${eventValueLabel(eventType, oldValue)} → ${eventValueLabel(eventType, newValue)}`
}

// Sleeping and uncertain states share a device.updated envelope. Old demo
// datasets even use device.offline for a sleeping watch.
function isProbeUpdate(event: NetworkEvent) {
  return event.event_type === 'device.updated' && event.reason_code?.code.startsWith('probe.')
}

export function eventLabel(event: NetworkEvent): string {
  if (isProbeUpdate(event) || event.event_type === 'device.offline') {
    if (event.new_value === 'sleeping') return t('events.sleeping')
    if (event.new_value === 'unknown') return t('events.unknown')
  }
  const key = `event.${event.event_type}`
  const label = t(key)
  return label === key ? event.event_type : label
}

export function eventChange(event: NetworkEvent): string {
  if (isProbeUpdate(event) && event.old_value && event.new_value) {
    return `${stateTokenLabel(event.old_value)} → ${stateTokenLabel(event.new_value)}`
  }
  return eventTransition(event.event_type, event.old_value, event.new_value)
}

// The original sample dataset predates reason codes. Restrict its wording
// to tagged sample rows, preserving messages from users and future servers.
function demoMessage(message: string): string {
  switch (message) {
    case 'no answer for 3 consecutive probes; watch is wrist worn': return t('events.watch_sleep')
    case 'first seen in the DHCP lease table': return t('events.first_dhcp')
    case 'manually added by the user': return t('events.manual')
    case 'DHCP lease renewed with a new address': return t('events.renewed')
  }
  const failed = message.match(/^(\d+) consecutive failed probes$/)
  if (failed) return t('events.failed', { count: failed[1] })
  const up = message.match(/^(\S+) link up at (\d+) Mbps$/)
  if (up) return t('events.port_up', { port: up[1], speed: up[2] })
  const speed = message.match(/^(\S+) negotiated \d+ Mbps$/)
  if (speed) return t('events.port_speed', { port: speed[1] })
  const neighbor = message.match(/^first seen in the IPv6 neighbour table on (\S+)$/)
  if (neighbor) return t('events.first_ndp', { port: neighbor[1] })
  const gateway = message.match(/^first seen as the default gateway on (\S+)$/)
  if (gateway) return t('events.gateway', { port: gateway[1] })
  return message
}

export function eventMessage(event: NetworkEvent): string {
  const raw = event.message || eventLabel(event)
  return translateReason(event.reason_code, event.evidence === 'demo dataset' ? demoMessage(raw) : raw)
}

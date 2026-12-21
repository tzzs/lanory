import { useMemo } from 'react'
import { Link } from 'react-router-dom'
import { ArrowUpRight, Router, EthernetPort, Cable } from 'lucide-react'
import { useTopology } from '@/hooks/useApi'
import { t } from '@/i18n'
import { formatSpeed } from '@/lib/devices'
import { Badge } from '@/components/ui'
import type { Overview, Topology } from '@/types/api'

// Link labels are user-editable and port names are not globally unique.
function portDistribution(topology?: Topology) {
  const namesByPort = new Map<string, string[]>()
  if (!topology) return { namesByPort, groupedPorts: new Set<string>(), unplaced: 0 }

  const local = topology.nodes.find(node => node.kind === 'device' && node.device?.is_self)
  const clients = new Map(topology.nodes.flatMap(node =>
    node.kind === 'device' && node.device && !node.device.is_self ? [[node.id, node.device.name] as const] : [],
  ))
  const groupedClients = new Set(topology.nodes.flatMap(node => node.unresolved ? node.children ?? [] : []))
  const mapped = new Set<string>()
  const groupedPorts = new Set<string>()
  const clientsByPort = new Map<string, Set<string>>()
  for (const edge of topology.edges) {
    if (edge.edge_type !== 'observed_mac_port' && edge.edge_type !== 'physical_link' && edge.edge_type !== 'wireless_assoc') continue
    const port = edge.source_interface_id
    if (!port || !clients.has(edge.target_id)) continue
    mapped.add(edge.target_id)
    if (edge.source_id !== local?.id) continue
    let members = clientsByPort.get(port)
    if (!members) {
      members = new Set()
      clientsByPort.set(port, members)
    }
    members.add(edge.target_id)
    if (groupedClients.has(edge.target_id)) groupedPorts.add(port)
  }
  for (const [port, members] of clientsByPort) namesByPort.set(port, [...members].map(id => clients.get(id)!))
  return { namesByPort, groupedPorts, unplaced: clients.size - mapped.size }
}

/** Compact view of the same observed port relationships used by the full map. */
export function NetworkSummary({ overview }: { overview: Overview }) {
  const topology = useTopology()
  const interfaces = overview.interfaces
  const self = topology.data?.nodes.find(n => n.kind === 'device' && n.device?.is_self)
  const device = self?.device
  const lanAddress = self?.addresses?.find(a => a.side === 'lan' && a.family === 'ipv4')?.address
    ?? self?.addresses?.find(a => a.side === 'lan')?.address
  const lanNetwork = topology.data?.nodes.find(n => n.kind === 'network' && !n.unresolved && n.network?.role === 'lan')?.network
  const routerAddress = lanAddress || self?.primary_ip || lanNetwork?.gateway_ip || lanNetwork?.cidr || '—'
  const isGenerated = !device?.name || (!device.is_manual && !device.is_locked &&
    (device.name === 'Unknown device' || /^Unknown (?:[0-9a-f]{6}|(?:[0-9a-f]{2}:){2}[0-9a-f]{2}|(?:[0-9]{1,3}\.){3}[0-9]{1,3}|[0-9a-f]*:[0-9a-f:]*:[0-9a-f:]*)$/i.test(device.name)))
  const routerName = isGenerated ? device?.model || device?.hostname || t('type.router') : device?.name
  const localInterfaces = device ? interfaces.filter(s => s.interface.device_id === device.id) : interfaces
  const wan = localInterfaces.find(s => s.interface.role === 'wan' && s.interface.carrier)
    ?? localInterfaces.find(s => s.interface.role === 'wan')
  const ports = localInterfaces.filter(s => s.interface.role === 'lan' && s.interface.is_physical)
  const { namesByPort, groupedPorts, unplaced } = useMemo(() => portDistribution(topology.data), [topology.data])

  return (
    <div className="px-5 py-5">
      <div className="flex flex-col items-center border-b border-border pb-5">
        <div className="flex flex-wrap items-center justify-center gap-2 rounded-md border border-border bg-surface-2 px-4 py-3 text-xs">
          <Cable size={16} className="text-accent" />
          <span className="text-sm font-semibold">WAN · {wan?.interface.name ?? '—'}</span>
          <Badge tone={wan?.interface.carrier ? 'success' : 'neutral'}>{wan ? t(wan.interface.carrier ? 'interface.up' : 'interface.no_carrier') : '—'}</Badge>
          <span className="tabular-nums text-muted">{formatSpeed(wan?.interface.speed_mbps)}</span>
        </div>
        <div className="h-6 border-l border-border" aria-hidden="true" />
        <div className="flex items-center gap-3">
          <div className="rounded-lg bg-accent/10 p-3"><Router size={22} className="text-accent" /></div>
          <div>
            <p className="text-sm font-semibold">{routerName}</p>
            <p className="mt-1 tabular-nums text-xs text-muted">{routerAddress}</p>
          </div>
        </div>
      </div>
      <div className="mb-3 mt-4 flex items-center justify-between text-xs">
        <span className="text-muted">{t('topology.port_distribution')}</span>
        <Link to="/topology" className="inline-flex items-center gap-1 text-accent">{t('overview.view_all')}<ArrowUpRight size={13} /></Link>
      </div>
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {ports.map(({ interface: port }) => {
          const clients = namesByPort.get(port.id) ?? []
          const group = groupedPorts.has(port.id)
          return (
            <div key={port.id} className="border-l-2 border-accent/35 bg-surface-2/60 px-3 py-3">
              <div className="flex items-center justify-between gap-2">
                <span className="inline-flex items-center gap-2 text-sm font-semibold"><EthernetPort size={14} />{port.name}</span>
                <span className="tabular-nums text-xs text-muted">{formatSpeed(port.speed_mbps)}</span>
              </div>
              <p className="mt-3 text-sm font-medium">{!topology.data || topology.isError ? '—' : t('topology.clients', { count: clients.length })}</p>
              <p className="mt-1 truncate text-[11px] text-muted" title={clients.join(', ')}>
                {group ? t('topology.segment_hint') : clients.slice(0, 2).join(' · ') || (port.carrier ? t('topology.select_node') : t('interface.no_carrier'))}
              </p>
            </div>
          )
        })}
      </div>
      {topology.isError ? <p className="mt-3 text-xs text-warning">{t('app.error')} · {t('nav.topology')}</p> : null}
      {unplaced ? <p className="mt-4 text-xs text-muted">{t('topology.unmapped_count', { count: unplaced })}</p> : null}
    </div>
  )
}

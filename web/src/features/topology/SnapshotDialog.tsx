import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { edgeTypeLabel, sourceLabel } from '@/lib/devices'
import type { DiscoverySource, EdgeStatus, EdgeType } from '@/types/api'
import { Download, Network, Upload } from 'lucide-react'
import { Button, Modal } from '@/components/ui'
import { stateTokenLabel, t } from '@/i18n'
import { request } from '@/lib/api'

interface Site { name: string; received_at: string }
interface Snapshot {
  generated_at: string
  demo: boolean
  nodes: { id: string; name: string; address?: string; state: string }[]
  edges: {
    source: string; target: string; kind: EdgeType; evidence: DiscoverySource; confidence: number
    status: EdgeStatus; unverified: boolean; source_port?: string; target_port?: string; observed_at: string
  }[]
}

const agents = '/topology/agents'

function GraphReport({ graph }: { graph: Snapshot }) {
  const names = new Map(graph.nodes.map(n => [n.id, n.name || n.address || n.id]))
  return (
    <div className="space-y-2 text-sm [overflow-wrap:anywhere]">
      <p className="text-xs text-muted">{graph.demo ? t('snap.demo') + ' · ' : ''}{t('snap.readonly')} · {t('snap.summary', {
        nodes: graph.nodes.length,
        links: graph.edges.length,
        time: new Date(graph.generated_at).toLocaleString(),
      })}</p>
      <details open>
        <summary className="cursor-pointer font-medium">{t('snap.links')}</summary>
        <ul className="divide-y divide-border">
          {graph.edges.map((edge, i) => (
            <li key={i} className="py-1.5">
              <div>{names.get(edge.source)} {edge.source_port} → {names.get(edge.target)} {edge.target_port}</div>
              <div className="text-xs text-muted">
                {edgeTypeLabel(edge.kind)} · {sourceLabel(edge.evidence)} · {' '}
                {edge.unverified || !edge.status || edge.status === 'unverified'
                  ? <strong className="text-warning">{t('topology.unverified')}</strong>
                  : <>{t(`snap.${edge.status}`)} · {Math.round(edge.confidence * 100)}%</>}
                {Date.parse(edge.observed_at) > 0 && <> · {new Date(edge.observed_at).toLocaleString()}</>}
              </div>
            </li>
          ))}
        </ul>
      </details>
      <details open>
        <summary className="cursor-pointer font-medium">{t('snap.devices')}</summary>
        <ul className="divide-y divide-border">
          {graph.nodes.map(n => <li key={n.id} className="flex flex-wrap gap-x-3 py-1.5">
            <span>{names.get(n.id)}</span><code className="text-xs">{n.address}</code>
            <span className="text-xs text-muted">{stateTokenLabel(n.state)}</span>
          </li>)}
        </ul>
      </details>
    </div>
  )
}

function download(graph: Snapshot) {
  const link = document.createElement('a')
  const url = URL.createObjectURL(new Blob([JSON.stringify(graph)], { type: 'application/json' }))
  link.href = url
  link.download = 'lanory-topology.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

function SnapshotContents() {
  const [site, setSite] = useState('')
  const [filePreview, setFilePreview] = useState<{ label: string; graph: Snapshot }>()
  const list = useQuery({
    queryKey: ['agents'], enabled: false, retry: false, gcTime: 0,
    queryFn: ({ signal }) => request<Site[]>(agents, { signal, cache: 'no-store' }),
  })
  const report = useQuery({
    queryKey: ['agents', site], enabled: !!site, retry: false, gcTime: 0,
    queryFn: ({ signal }) => request<Snapshot>(agents + '/' + encodeURIComponent(site), { signal, cache: 'no-store' }),
  })
  const sites = list.data
  const preview = site ? (report.data && { label: site, graph: report.data }) : filePreview
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function run(task: () => Promise<void>) {
    setError('')
    setBusy(true)
    try {
      await task()
    } catch {
      setError(t('snap.invalid'))
    } finally {
      setBusy(false)
    }
  }

  async function refresh() {
    setSite('')
    await list.refetch({ throwOnError: true })
  }

  async function importFile(file: File) {
    setFilePreview(undefined)
    setSite('')
    if (file.size > 1024 * 1024) {
      setError(t('snap.filesize'))
      return
    }
    const graph = await request<Snapshot>('/topology/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: await file.text(),
    })
    setFilePreview({ label: file.name, graph })
  }

  async function remove(name: string) {
    if (!window.confirm(t('snap.confirm', { name }))) return
    await request(agents + '/' + encodeURIComponent(name), { method: 'DELETE' })
    await refresh()
  }

  return (
    <div className="max-h-[60dvh] space-y-4 overflow-y-auto" aria-busy={busy}>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" disabled={busy} onClick={() => void run(async () => download(await request<Snapshot>('/topology/export')))}>
          <Download size={14} />{t('snap.export')}
        </Button>
        <Button size="sm" disabled={busy} onClick={() => void run(refresh)}><Network size={14} />{t('snap.agents')}</Button>
      </div>
      <label className="block text-sm">
        <span className="mb-1 flex items-center gap-1"><Upload size={14} />{t('snap.file')}</span>
        <input className="block max-w-full text-xs file:mr-2 file:cursor-pointer file:rounded file:border file:border-border file:px-2 file:py-1"
          type="file" disabled={busy} accept=".json,application/json" onChange={e => {
            const file = e.target.files?.[0]
            e.target.value = ''
            if (file) void run(() => importFile(file))
          }} />
      </label>
      {(busy || report.isFetching) && <p role="status">{t('app.loading')}</p>}
      {(error || report.isError) && <p role="alert" className="text-sm text-danger">{error || t('snap.invalid')}</p>}
      {sites?.length === 0 && <p className="text-xs text-muted">{t('snap.empty')}</p>}
      {sites?.map(site => (
        <div key={site.name} className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={busy} onClick={() => {
            setError('')
            setFilePreview(undefined)
            setSite(site.name)
          }}>{site.name}</Button>
          <span className="text-xs text-muted">{t('snap.reported', { time: new Date(site.received_at).toLocaleString() })}</span>
        </div>
      ))}
      {preview && <section>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="font-semibold [overflow-wrap:anywhere]">{preview.label}</h3>
          {site && <Button size="sm" disabled={busy} onClick={() => void run(() => remove(site))}>{t('snap.remove')}</Button>}
        </div>
        <GraphReport graph={preview.graph} />
      </section>}
    </div>
  )
}

/** The local canvas stays mounted so file previews preserve unsaved positions. */
export function SnapshotDialog() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button size="sm" onClick={() => setOpen(true)}><Network size={14} />{t('snap.title')}</Button>
      <Modal width="lg" open={open} onClose={() => setOpen(false)} title={t('snap.title')} description={t('snap.privacy')}>
        <SnapshotContents />
      </Modal>
    </>
  )
}

import { useRef, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { Button, Card, CardBody, CardHeader, Checkbox, Input, Label, SectionHeader, Select, Table, TBody, TD, TH, THead, TR } from '@/components/ui'
import { t } from '@/i18n'
import { ApiError, readToken, request } from '@/lib/api'
import { useUIStore } from '@/stores/ui'
import { OmadaFields } from './OmadaFields'

interface Client {
  mac: string
  name?: string
  ip?: string
  connection?: string
  band?: string
  ssid?: string
  ap?: string
  signal_dbm?: string
  online?: string
  bridge_port?: string
  device_id?: string
  device_name?: string
}

interface Report {
  vendor: string
  outcome: string
  address?: string
  checked_at: string
  clients: Client[]
  capabilities: string[]
  requests: number
  truncated?: boolean
  model?: string
  firmware?: string
  mode?: string
}

interface Status {
  vendors: string[]
  reports: Report[]
}

const samples: Record<string, string> = {
  tplink: 'Client Name,Client MAC,Client IP,Connection,SSID,Radio Band,RSSI',
  asus: 'Name,MAC Address,IP Address,Interface',
  huawei: 'HostName,HostMACAddress,HostIPAddress,InterfaceType',
  snmp: '.1.3.6.1.2.1.17.4.3.1.2.2.17.34.51.68.183 = INTEGER: 2',
}
const limit = 256 * 1024

export function Adapters({ demo }: { demo: boolean }) {
  const [open, setOpen] = useState(false)
  return (
    <Card>
      <CardHeader>
        <SectionHeader
          title={t('adapters.title')}
          actions={
            <Button size="sm" aria-expanded={open} aria-controls="adapter-panel" onClick={() => setOpen(!open)}>
              {t(open ? 'app.close' : 'adapters.open')}
            </Button>
          }
        />
      </CardHeader>
      <CardBody id="adapter-panel" className="space-y-3">
        <p className="text-xs text-muted">{t('adapters.about')}</p>
        {open && (demo || !readToken() ? <p role="status">{t('adapters.locked')}</p> : <AdapterPanel />)}
      </CardBody>
    </Card>
  )
}

function AdapterPanel() {
  const status = useQuery({
    queryKey: ['adapters'],
    queryFn: ({ signal }) => request<Status>('/adapters', { signal, cache: 'no-store' }),
    retry: false,
    gcTime: 0,
  })
  const [vendor, setVendor] = useState('tplink')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const snapshot = useRef<HTMLTextAreaElement>(null)
  const [fetchExport, setFetchExport] = useState(false)
  const supportsExport = Object.hasOwn(samples, vendor)
  const offline = supportsExport && !fetchExport
  const exportFile = vendor === 'snmp' ? 'snmp.txt' : vendor + '.csv'
  const report = status.data?.reports.find((r) => r.vendor === vendor)
  const locked = !offline && !window.isSecureContext

  async function loadFile(file: File) {
    setBusy(true)
    setError('')
    try {
      if (file.size > limit) throw new Error()
      const body = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
      if (snapshot.current) snapshot.current.value = body
    } catch {
      if (snapshot.current) snapshot.current.value = ''
      setError('adapters.invalid')
    } finally {
      setBusy(false)
    }
  }

  // Do not put credentials or raw tables into a query/mutation cache, settings
  // state, URLs, or persistent storage. A read is never retried automatically.
  async function perform(form?: HTMLFormElement) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      if (form) {
        const data = Object.fromEntries(new FormData(form))
        form.querySelectorAll<HTMLInputElement>('input[type="password"]').forEach((secret) => { secret.value = '' })
        if (vendor === 'snmpv3' && !validSnmpFields(data)) {
          setError('adapters.snmpv3Lengths')
          return
        }
        if (offline && new TextEncoder().encode(String(data.snapshot)).length > limit) {
          setError('adapters.invalid')
          return
        }
        await request<Report>('/adapters/read', {
          method: 'POST', body: JSON.stringify({ vendor, ...data }), redirect: 'error', cache: 'no-store',
        })
        form.reset()
      } else {
        await request<void>('/adapters/' + encodeURIComponent(vendor), { method: 'DELETE' })
      }
      await status.refetch()
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) setError('adapters.busy')
      else if (e instanceof ApiError && (e.status === 400 || e.status === 413)) {
        setError(offline ? 'adapters.invalid' : 'adapters.invalidLive')
      } else setError('adapters.failed')
    } finally {
      setBusy(false)
    }
  }

  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (!locked) void perform(e.currentTarget)
  }

  if (status.isError) {
    const denied = status.error instanceof ApiError && [401, 403].includes(status.error.status)
    return (
      <div className="space-y-2">
        <p role="alert" className="text-xs">{t(denied ? 'adapters.locked' : 'adapters.failed')}</p>
        <Button size="sm" onClick={() => void status.refetch()}>{t('app.retry')}</Button>
      </div>
    )
  }
  if (!status.data) return <p role="status">{t('app.loading')}</p>
  return (
    <>
      <p className="text-xs text-muted">{t('adapters.memory')}</p>
      <div>
        <Label htmlFor="adapter-source">{t('adapters.vendor')}</Label>
        <Select id="adapter-source" className="max-w-xs" value={vendor} disabled={busy}
          onChange={(e) => { setError(''); setFetchExport(false); setVendor(e.target.value) }}>
          {status.data.vendors.map((v) => (
            <option key={v} value={v}>{t('adapters.' + v)}</option>
          ))}
        </Select>
      </div>
      {supportsExport && (
        <Checkbox label={t('adapters.fetchExport')} disabled={busy} checked={fetchExport}
          onChange={(e) => { setError(''); setFetchExport(e.target.checked) }} />
      )}
      {locked ? <p className="text-xs text-muted">{t('adapters.secure')}</p> : (
        <form key={vendor + String(offline)} autoComplete="off" onSubmit={submit} method="post">
          <fieldset className="min-w-0 space-y-3" disabled={busy}>
            {offline ? (
              <>
                <p className="text-xs text-muted">{t(vendor === 'snmp' ? 'adapters.snmpHelp' : 'adapters.export')}</p>
                <div>
                  <Label htmlFor="adapter-export">{t('adapters.snapshot')}</Label>
                  <textarea name="snapshot" id="adapter-export" ref={snapshot} rows={4} required
                    className="w-full rounded-md border border-border bg-surface p-2 font-mono text-xs text-fg"
                    placeholder={samples[vendor]} spellCheck={false} maxLength={limit} />
                </div>
                <input type="file" className="block w-full text-xs" accept=".csv,.tsv,.txt"
                  aria-label={t('adapters.file')} onChange={(e) => {
                    const file = e.target.files?.[0]
                    if (file) void loadFile(file)
                    e.target.value = ''
                  }} />
              </>
            ) : vendor === 'omada' ? <OmadaFields /> : vendor === 'snmpv3' ? <Snmpv3Fields /> : (
              <>
                <p className="text-xs text-muted">{supportsExport
                  ? t('adapters.exportHelp', { file: exportFile })
                  : t('adapters.' + vendor + 'Help')}</p>
                <div className="grid gap-3 sm:grid-cols-3">
                  <div>
                    <Label htmlFor="adapter-ip">{t('adapters.address')}</Label>
                    <Input id="adapter-ip" name="address" required maxLength={45} />
                  </div>
                  {vendor === 'generic' && (
                    <div>
                      <Label htmlFor="adapter-user">{t('adapters.user')}</Label>
                      <Input id="adapter-user" name="username" required maxLength={128} />
                    </div>
                  )}
                  <div>
                    <Label htmlFor="adapter-secret">{t(supportsExport ? 'adapters.exportToken' : vendor === 'generic' ? 'adapters.password' : 'adapters.token')}</Label>
                    <Input id="adapter-secret" type="password" name="secret" required maxLength={4096} autoComplete="off" />
                  </div>
                </div>
              </>
            )}
            <Button type="submit" variant="primary" size="sm">
              {t(busy ? 'app.loading' : offline ? 'adapters.compare' : 'adapters.read')}
            </Button>
          </fieldset>
        </form>
      )}
      {error && <p role="alert" className="text-xs text-danger">{t(error)}</p>}
      {report && <AdapterResult report={report} busy={busy} clear={() => void perform()} />}
    </>
  )
}

function validSnmpFields(data: Record<string, FormDataEntryValue>) {
  const encoder = new TextEncoder()
  function valid(value: FormDataEntryValue, min: number, max: number) {
    if (typeof value !== 'string' || !value.trim()) return false
    const length = encoder.encode(value).length
    return length >= min && length <= max
  }
  return valid(data.username, 1, 32) && valid(data.secret, 8, 128) && valid(data.privacy_secret, 8, 128)
}

function Snmpv3Fields() {
  return (
    <>
      <p className="text-xs text-muted">{t('adapters.snmpv3Help')}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        <div>
          <Label htmlFor="adapter-ip">{t('adapters.address')}</Label>
          <Input id="adapter-ip" name="address" required maxLength={45} />
        </div>
        <div>
          <Label htmlFor="adapter-user">{t('adapters.user')}</Label>
          <Input id="adapter-user" name="username" required maxLength={32} />
        </div>
        <div>
          <Label htmlFor="adapter-secret">{t('adapters.authPassphrase')}</Label>
          <Input id="adapter-secret" type="password" name="secret" required maxLength={128} autoComplete="off" />
        </div>
        <div>
          <Label htmlFor="adapter-privacy">{t('adapters.privacyPassphrase')}</Label>
          <Input id="adapter-privacy" type="password" name="privacy_secret" required maxLength={128} autoComplete="off" />
        </div>
      </div>
    </>
  )
}

function AdapterResult({ report, busy, clear }: { report: Report; busy: boolean; clear: () => void }) {
  const selectDevice = useUIStore((s) => s.selectDevice)
  const matched = report.clients.filter((row) => row.device_id).length
  return (
    <div className="space-y-2 border-t border-border pt-3 text-xs">
      <div className="flex items-center justify-between gap-2">
        <p role="status" className="font-medium">{t(report.vendor === 'snmpv3' && report.outcome === 'unreachable'
          ? 'adapters.snmpv3Unreachable' : 'adapters.outcome.' + report.outcome)}</p>
        <Button size="sm" variant="ghost" disabled={busy} onClick={clear}>{t('adapters.clear')}</Button>
      </div>
      <p className="break-words text-muted">
        {[new Date(report.checked_at).toLocaleString(), report.address, report.model, report.firmware, report.mode].filter(Boolean).join(' · ')}
      </p>
      <p>{t('adapters.stats', { count: report.clients.length, matched, requests: report.requests })}</p>
      {report.capabilities.length > 0 && (
        <p className="text-muted">{report.capabilities.map((v) => t('adapters.cap.' + v)).join(' · ')}</p>
      )}
      {report.truncated && <p>{t('adapters.truncated')}</p>}
      {report.clients.length > 0 && (
        <div className="max-h-80 overflow-auto">
          <Table>
            <THead><TR>
              <TH>{t('adapters.client')}</TH>
              <TH>{t('adapters.observed')}</TH>
              <TH>{t('adapters.match')}</TH>
            </TR></THead>
            <TBody>
              {report.clients.map((row) => (
                <TR key={row.mac}>
                  <TD>
                    <div>{row.name}</div>
                    <div className="font-mono text-xs">{row.mac}</div>
                    <div className="text-xs text-muted">{row.ip}</div>
                  </TD>
                  <TD>
                    {[row.connection && t('adapters.' + row.connection), row.ap, row.ssid, row.band,
                      row.signal_dbm && row.signal_dbm + ' dBm', row.bridge_port && t('adapters.port', { port: row.bridge_port }),
                      row.online && t(row.online === 'true' ? 'state.online' : 'state.offline')].filter(Boolean).join(' · ') || '—'}
                  </TD>
                  <TD>
                    {row.device_id ? (
                      <Link className="text-accent underline" to="/topology" onClick={() => selectDevice(row.device_id ?? null)}>
                        {row.device_name || row.mac}
                      </Link>
                    ) : t('adapters.unmatched')}
                  </TD>
                </TR>
              ))}
            </TBody>
          </Table>
        </div>
      )}
    </div>
  )
}

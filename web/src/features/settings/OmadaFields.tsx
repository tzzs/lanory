import { Input, Label } from '@/components/ui'
import { t } from '@/i18n'

const idPattern = String.raw`[A-Za-z0-9_\-]{1,64}`

export function OmadaFields() {
  return (
    <>
      <p className="text-xs text-muted">{t('adapters.omadaHelp')}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        <div>
          <Label htmlFor="adapter-ip">{t('adapters.address')}</Label>
          <Input id="adapter-ip" name="address" required maxLength={45} autoCapitalize="off" spellCheck={false} />
        </div>
        <div>
          <Label htmlFor="omada-controller">{t('adapters.omadaController')}</Label>
          <Input id="omada-controller" name="controller_id" required maxLength={64} pattern={idPattern}
            title={t('adapters.omadaIDFormat')} autoCapitalize="off" spellCheck={false} />
        </div>
        <div>
          <Label htmlFor="omada-site">{t('adapters.omadaSite')}</Label>
          <Input id="omada-site" name="site_id" required maxLength={64} pattern={idPattern}
            title={t('adapters.omadaIDFormat')} autoCapitalize="off" spellCheck={false} />
        </div>
        <div>
          <Label htmlFor="adapter-secret">{t('adapters.omadaToken')}</Label>
          <Input id="adapter-secret" name="secret" type="password" required maxLength={4096}
            autoComplete="off" aria-describedby="omada-token-hint" />
        </div>
      </div>
      <p id="omada-token-hint" className="text-xs text-muted">{t('adapters.omadaTokenHint')}</p>
    </>
  )
}

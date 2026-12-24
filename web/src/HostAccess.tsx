import type { App } from './api'
import { t } from './i18n'

/** The host folders an app was found unable to use: which, for whom, and what to do about it. */
export default function HostAccessProblems({ app }: { app: App }) {
  const denied = (app.bindAccess ?? []).filter((a) => a.read === 'denied' || a.write === 'denied')
  if (!denied.length) return null
  const user = app.runAs ?? ''
  return (
    <div className="banner banner-warn" role="status">
      <span className="dot dot-warn" />
      <div>
        {denied.map((a) => {
          const path = app.bindMounts?.find((m) => m.target === a.target)?.source ?? a.target
          const text =
            a.read !== 'denied'
              ? t('L’app tourne avec l’utilisateur {user}, qui ne peut pas écrire dans {path}.', { user, path })
              : a.write !== 'denied'
                ? t('L’app tourne avec l’utilisateur {user}, qui ne peut pas lire {path}.', { user, path })
                : t('L’app tourne avec l’utilisateur {user}, qui ne peut ni lire ni écrire dans {path}.', { user, path })
          return <p key={a.target}>{text}</p>
        })}
        <small>
          {app.stackId
            ? t('Donnez ce droit à cet utilisateur (uid:gid) sur la machine, ou indiquez dans le Compose, avec user:, un utilisateur de la machine qui l’a déjà.')
            : t('Donnez ce droit à cet utilisateur (uid:gid) sur la machine, ou indiquez dans Configuration un utilisateur de la machine qui l’a déjà.')}{' '}
          {t('Forgeyard ne change jamais les droits des dossiers. Nouvelle vérification chaque minute.')}
        </small>
      </div>
    </div>
  )
}

/** The user an app's container runs as: the image's own when empty. */
export function RunUserField({ value, onChange, saved, sandbox, locked, disabled }: { value: string; onChange: (user: string) => void; saved?: App; sandbox: boolean; locked: boolean; disabled: boolean }) {
  return (
    <details className="field" open={!!saved?.user}>
      <summary>
        {t('Utilisateur du conteneur')} <span className="muted">· {value || t('celui de l’image')}</span>
      </summary>
      <input
        className="mono"
        aria-label={t('Utilisateur du conteneur')}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder="1000:1000"
        pattern="\s*\d+(:\d+)?\s*"
        title={t('Un uid ou uid:gid, en chiffres')}
        disabled={disabled || locked}
      />
      <small>
        {t('L’uid, ou uid:gid, d’un utilisateur de la machine : l’app aura ses droits sur les dossiers montés. Laissez vide pour garder celui de l’image. Toutes les images ne le supportent pas.')}
        {locked && ` ${t('Cette app a des dossiers de la machine : seul son propriétaire ou un admin change son utilisateur.')}`}
      </small>
      {value.trim() !== (saved?.user ?? '') && (saved || sandbox) && (
        <p className="state-warn" role="status">
          {saved && t('Les volumes et fichiers déjà créés restent à l’ancien utilisateur : le nouveau peut ne pas y avoir accès. Forgeyard ne les modifie pas.')}
          {sandbox && value.trim() !== '' && ` ${t('Le /root d’une sandbox appartient à root : un autre utilisateur n’y a pas accès.')}`}
        </p>
      )}
    </details>
  )
}

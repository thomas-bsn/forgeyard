import { useEffect, useState } from 'react'
import { api, errorMessage, type App, type AppVersion } from './api'
import { Modal } from './ui'
import { formatDateTime, formatNumber, t } from './i18n'

const POLL_MS = 6000

const when = (v: AppVersion) => formatDateTime(v.onlineAt, { day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' })

/** The digest that tells two images of the same tag apart, as Docker shortens it. */
const shortDigest = (v: AppVersion) => v.imageDigest.slice(v.imageDigest.indexOf('sha256:') + 7).slice(0, 12)

/** The versions of an app that really went online, to go back to one. */
export default function Versions({ app, canRestore, onChange }: { app: App; canRestore: boolean; onChange: () => void }) {
  const [versions, setVersions] = useState<AppVersion[] | null>(null)
  const [picked, setPicked] = useState<AppVersion | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let live = true
    const load = () =>
      api.appVersions(app.id).then(
        (v) => {
          if (!live) return
          setVersions(v)
          setError('')
        },
        (err) => live && setError(errorMessage(err)),
      )
    load()
    const id = setInterval(load, POLL_MS)
    return () => {
      live = false
      clearInterval(id)
    }
  }, [app.id, app.updatedAt])

  if (!versions) return error ? <p className="error">{error}</p> : <div className="empty-state">{t('Chargement…')}</div>
  if (versions.length === 0) return <div className="empty-state">{t('Aucune version pour le moment : chaque version mise en ligne s’affichera ici, une fois l’agent du node à jour.')}</div>
  return (
    <div className="access">
      <p className="muted">{t('Les 10 dernières versions mises en ligne. Revenir à l’une d’elles relance son image exacte, même si son tag a changé depuis ; « Redéployer » reprend ensuite la dernière image du tag.')}</p>
      <ul className="access-list">
        {versions.map((v) => (
          <li key={v.id} className="setting-row">
            <span>
              <strong>{when(v)}</strong> {v.current && <span className="badge badge-accent">{t('Actuelle')}</span>}
              <br />
              <span className="mono">{v.image}</span> <span className="muted" title={v.imageDigest}>{shortDigest(v)}</span>
              <br />
              <span className="muted">
                {v.github ? `${v.github.repo} · ${v.github.branch} · ${v.github.commit?.slice(0, 7)}` : v.built ? t('Dockerfile') : t('Image Docker')}
                {v.by && ` · ${t('par {name}', { name: v.by })}`}
              </span>
            </span>
            {canRestore && v.restorable && (
              <button type="button" className="btn btn-small" disabled={app.suspended} onClick={() => setPicked(v)}>
                {t('Revenir à cette version')}
              </button>
            )}
          </li>
        ))}
      </ul>
      {error && <p className="error">{error}</p>}
      {picked && (
        <RestoreModal
          app={app}
          version={picked}
          onClose={() => setPicked(null)}
          onRestored={() => {
            setPicked(null)
            onChange()
          }}
        />
      )}
    </div>
  )
}

function RestoreModal({ app, version: v, onClose, onRestored }: { app: App; version: AppVersion; onClose: () => void; onRestored: () => void }) {
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function restore() {
    setBusy(true)
    setError('')
    try {
      await api.restoreAppVersion(app.id, v.id)
      onRestored()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  const volumes = app.volumes.filter((x) => !x.builtin).map((x) => x.path)
  const sameVolumes = volumes.length === v.volumes.length && volumes.every((p) => v.volumes.includes(p))
  const env = v.env ?? {}
  const variables = [
    { names: env.changed, label: t('Reprennent leur ancienne valeur') },
    { names: env.added, label: t('Reviennent') },
    { names: env.removed, label: t('Disparaissent') },
  ].filter((x) => x.names?.length)

  return (
    <Modal
      title={t('Revenir à la version du {date}', { date: when(v) })}
      subtitle={v.image}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose} disabled={busy}>
            {t('Annuler')}
          </button>
          <button type="button" className="btn btn-primary" onClick={restore} disabled={busy}>
            {t('Revenir à cette version')}
          </button>
        </>
      }
    >
      <p>{t('Son image et toute sa configuration de l’époque sont redéployées. Si elle ne démarre pas, l’app se comporte comme pour tout déploiement raté.')}</p>
      <p>
        <strong>{t('Les données des volumes ne reviennent pas en arrière :')}</strong> {t('elles restent telles qu’elles sont aujourd’hui.')}
      </p>
      {v.built && <p>{t('Si l’image construite n’est plus sur le node, elle est reconstruite depuis le Dockerfile : le résultat peut différer de l’époque (image de base, paquets et code téléchargés).')}</p>}
      <dl className="kv">
        {v.port !== app.port && (
          <>
            <dt>Port</dt>
            <dd>{`${app.port} → ${v.port}`}</dd>
          </>
        )}
        {v.memoryMb !== app.memoryMb && (
          <>
            <dt>{t('Mémoire')}</dt>
            <dd>{`${app.memoryMb} → ${v.memoryMb} ${t('Mo')}`}</dd>
          </>
        )}
        {(v.cpuReservation ?? 0) !== (app.cpuReservation ?? 0) && (
          <>
            <dt>{t('CPU réservé')}</dt>
            <dd>{`${formatNumber(app.cpuReservation ?? 0)} → ${t('{n} cœurs', { n: formatNumber(v.cpuReservation ?? 0) })}`}</dd>
          </>
        )}
        {(v.user ?? '') !== (app.user ?? '') && (
          <>
            <dt>{t('Utilisateur du conteneur')}</dt>
            <dd>{`${app.user || t('celui de l’image')} → ${v.user || t('celui de l’image')}`}</dd>
          </>
        )}
        {!sameVolumes && (
          <>
            <dt>{t('Volumes')}</dt>
            <dd className="mono">{`${volumes.join(', ') || t('aucun')} → ${v.volumes.join(', ') || t('aucun')}`}</dd>
          </>
        )}
        {JSON.stringify(v.gpu) !== JSON.stringify(app.gpu) && (
          <>
            <dt>GPU</dt>
            <dd>{t('La demande de GPU change')}</dd>
          </>
        )}
      </dl>
      <h3>{t('Variables')}</h3>
      {variables.length === 0 ? (
        <p className="muted">{t('Aucune variable ne change.')}</p>
      ) : (
        <ul>
          {variables.map((x) => (
            <li key={x.label}>
              {t('{what} :', { what: x.label })} <span className="mono">{x.names!.join(', ')}</span>
            </li>
          ))}
        </ul>
      )}
      {error && <p className="error">{error}</p>}
    </Modal>
  )
}

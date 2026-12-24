import { useEffect, useState } from 'react'
import { api, errorMessage, type BindRequest, type BindMount } from './api'
import { formatNumber, t } from './i18n'

// Getters: read in the current language at each use, not frozen at module load.
const statusLabels: Record<string, string> = {
  get pending() { return t('En attente du superadmin') },
  get cancelled() { return t('Annulée') },
  get refused() { return t('Refusée') },
  get approving() { return t('Approbation et création en cours') },
  get failed() { return t('Création impossible') },
  get created() { return t('Créée') },
}

export const bindStatusLabels = statusLabels
const statusTone: Record<string, string> = { pending: 'warn', approving: 'warn', created: 'up', failed: 'down', refused: 'down' }

/** A request to mount folders of a node, shown in the Support: what it asks, and for a superadmin the decision. */
export function BindRequestDetail({ id, superadmin, onChange }: { id: number; superadmin: boolean; onChange: () => void }) {
  const [request, setRequest] = useState<BindRequest | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [reason, setReason] = useState('')
  const [validated, setValidated] = useState<BindMount[] | null>(null)
  const [secrets, setSecrets] = useState<Record<string, string> | null>(null)
  const requestName = request?.config.stack?.name ?? request?.config.name ?? t('Demande')
  const load = () => api.bindRequest(id).then((r) => { setRequest(r); setError('') }, (err) => setError(errorMessage(err)))
  useEffect(() => {
    let live = true
    const refresh = () => api.bindRequest(id).then((r) => { if (live) { setRequest(r); setError('') } }, (err) => live && setError(errorMessage(err)))
    refresh()
    const timer = setInterval(refresh, 15000)
    return () => { live = false; clearInterval(timer) }
  }, [id])
  async function act(action: () => Promise<unknown>) {
    setBusy(true); setError('')
    try { await action(); await load(); onChange() } catch (err) { setError(errorMessage(err)) }
    finally { setBusy(false) }
  }
  if (!request) return error ? <p className="error" role="alert">{error}</p> : <p className="muted">{t('Demande introuvable ou chargement en cours.')}</p>
  return <>
    {error && <p className="error" role="alert">{error}</p>}
    <article className="panel bind-request">
      <div className="bind-request-head"><div><span className="bind-request-kind">{t('Accès aux dossiers')}</span><h2>{requestName}</h2></div><span className={`overview-status ${statusTone[request.status] ?? ''}`}>{statusLabels[request.status] ?? request.status}</span></div>
      {request.appId && <p><a className="btn" href={`#/apps/${request.appId}`}>{t('Ouvrir l’app')}</a> · {t('Déploiement : {state}', { state: request.deploymentState ?? t('en attente') })}</p>}
      {request.stackId && <p><a className="btn" href={`#/projects/${request.stackId}`}>{t('Ouvrir le projet')}</a></p>}
      {request.config.change && request.status === 'created' && <p><a className="btn" href={request.config.change.resourceType === 'stack' ? `#/projects/${request.config.change.resourceId}` : `#/apps/${request.config.change.resourceId}`}>{t('Ouvrir la ressource modifiée')}</a></p>}
      {request.deploymentError && <p className="error" role="alert">{request.deploymentError}</p>}
      {superadmin && (request.status === 'pending' || request.status === 'failed') && <div className="actions">
        <button className="btn" type="button" disabled={busy} onClick={() => act(async () => setValidated(await api.validateBindRequest(request.id)))}>{t('Vérifier les chemins sur le node')}</button>
        <button className="btn btn-primary" type="button" disabled={busy} onClick={() => act(() => request.status === 'failed' ? api.retryBindRequest(request.id) : api.approveBindRequest(request.id))}>{request.status === 'failed' ? t('Relancer la création') : t('Approuver et créer')}</button>
      </div>}
      {validated && <div><h3>{t('Chemins vérifiés par l’agent')}</h3><p className="muted">{t('L’approbation vérifiera à nouveau les chemins.')}</p><ul>{validated.map((m,i) => <li key={i}>{m.service && <strong>{m.service}: </strong>}<code>{m.source}</code> → <code>{m.target}</code> ({m.readOnly ? t('lecture seule') : t('lecture / écriture')})</li>)}</ul></div>}
      {request.reason && <p><strong>{t('Motif :')}</strong> {request.reason}</p>}
      <dl className="aside-facts"><dt>{t('Auteur')}</dt><dd>{request.authorName}</dd><dt>Node</dt><dd>{request.nodeName}</dd>{request.config.stack ? <><dt>Type</dt><dd>{t('Projet Compose')}</dd><dt>Services</dt><dd>{request.config.stack.compose.match(/^\s{2}[a-z0-9][a-z0-9_-]*:/gm)?.length ?? '—'}</dd></> : <><dt>{t('Source')}</dt><dd>{request.config.kind === 'sandbox' ? 'Sandbox · SSH' : request.config.dockerfile ? 'Dockerfile' : t('Image Docker')}</dd>{request.config.dockerfile ? <><dt>Dockerfile</dt><dd><pre className="mono">{request.config.dockerfile}</pre></dd></> : <><dt>Image</dt><dd>{request.config.image}</dd></>}<dt>Port</dt><dd>{request.config.kind === 'sandbox' ? t('Aucune adresse web') : request.config.port}</dd><dt>{t('Mémoire')}</dt><dd>{request.config.memoryMb} {t('Mo')}</dd>{!!request.config.cpuReservation && <><dt>{t('CPU réservé')}</dt><dd>{t('{n} cœurs', { n: formatNumber(request.config.cpuReservation) })}</dd></>}</>}</dl>
      {request.config.stack && <details className="field"><summary>{t('Compose soumis')}</summary><pre className="mono">{request.config.stack.compose}</pre></details>}
      {request.config.change && <p className="hint">{request.config.change.resourceType === 'stack' ? t('Modification de projet #{id}', { id: request.config.change.resourceId }) : t('Modification d’app #{id}', { id: request.config.change.resourceId })} · {t('node cible : {node}.', { node: request.nodeName })} {t('La configuration actuelle reste active jusqu’à l’approbation.')}</p>}
      <h3>{t('Montages demandés')}</h3>
      <div className="table-scroll"><table><thead><tr>{request.config.stack && <th>{t('Service')}</th>}<th>{t('Source sur l’hôte')}</th><th>{t('Destination')}</th><th>{t('Accès')}</th></tr></thead><tbody>{request.config.bindMounts.map((m,i) => <tr key={i}>{request.config.stack && <td>{m.service}</td>}<td><code>{m.source}</code></td><td><code>{m.target}</code></td><td>{m.readOnly ? t('Lecture seule') : t('Lecture / écriture')}</td></tr>)}</tbody></table></div>
      {!!request.config.volumes?.length && <p>{t('Volumes Docker :')} {request.config.volumes.map((v) => <code key={v}>{v} </code>)}</p>}
      {request.config.gpu && <p>{t('GPU :')} {request.config.gpu.all ? t('tous les GPU NVIDIA du node') : request.config.gpu.ids?.join(', ')}</p>}
      {request.config.user && <p>{t('Utilisateur du conteneur')} : <code>{request.config.user}</code></p>}
      {request.config.logoImage && <img className="app-logo" width={64} height={64} src={request.config.logoImage} alt={t('Logo soumis')} />}
      <p>{t('Variables conservées : {names}. Leurs valeurs ne sont pas affichées.', { names: request.envKeys.join(', ') || t('aucune') })}</p>
      {superadmin && request.envKeys.length > 0 && <>
        <button className="btn" type="button" disabled={busy} onClick={() => secrets ? setSecrets(null) : act(async () => setSecrets(await api.revealBindRequest(request.id)))}>{secrets ? t('Masquer les variables secrètes') : t('Révéler les variables secrètes')}</button>
        {secrets && <pre className="mono">{JSON.stringify(secrets, null, 2)}</pre>}
      </>}
      {request.status === 'pending' && (superadmin ? <form onSubmit={(e) => { e.preventDefault(); act(() => api.refuseBindRequest(request.id, reason)) }}>
        <label className="field"><span>{t('Motif du refus')}</span><textarea required maxLength={2000} value={reason} onChange={(e) => setReason(e.target.value)} /></label>
        <button className="btn" type="submit" disabled={busy || !reason.trim()}>{t('Refuser la demande')}</button>
      </form> : <button className="btn" type="button" disabled={busy} onClick={() => act(() => api.cancelBindRequest(request.id))}>{t('Annuler ma demande')}</button>)}
      {!superadmin && request.status === 'failed' && request.config.change && <button className="btn" type="button" disabled={busy} onClick={() => act(() => api.cancelBindRequest(request.id))}>{t('Annuler cette demande en échec')}</button>}
      {request.status === 'pending' && <p className="muted">{t('Cette configuration est figée. Pour la changer, annule la demande en attente et refais-en une.')}</p>}
    </article>
  </>
}

import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import {
  api,
  ApiError,
  errorMessage,
  type AccessRole,
  type App,
  type BackupOwner,
  type BackupPolicy,
  type BindNode,
  type ComposeError,
  type ComposePortCandidate,
  type NodeChoice,
  type Snapshot,
  type Stack,
  type StackPreview,
  type StackState,
  type StackVolume,
} from './api'
import { appTone, Dot, LogoChooser, Logs, SourcePick, stateText, type Source } from './Apps'
import { AppLogo, formatBytes, Modal, OwnerChip, roomLeft, since, Switch, useRedeploy } from './ui'
import HostAccessProblems from './HostAccess'
import Access, { RoleBadge } from './Access'
import { addBindToCompose, changeComposeBind, composeBinds, composeServices } from './composeBind'
import { formatDateTime, formatNumber, t } from './i18n'

export const projectStates: Record<StackState, { label: string; tone: 'up' | 'warn' | 'down' | '' }> = {
  // Getters: read in the current language at each use, not frozen at module load.
  pending: { get label() { return t('En attente') }, tone: '' },
  running: { get label() { return t('En ligne') }, tone: 'up' },
  deploying: { get label() { return t('Déploiement…') }, tone: 'warn' },
  stopped: { get label() { return t('Arrêtée') }, tone: '' },
  error: { get label() { return t('Un service plante') }, tone: 'down' },
  blocked: { get label() { return t('Bloquée') }, tone: 'down' },
  'node-offline': { get label() { return t('Node hors ligne') }, tone: 'down' },
}

const composeExample = () => `services:
  db:
    image: postgres:17-alpine
    environment:
      POSTGRES_PASSWORD: \${DB_PASSWORD}
    volumes:
      - data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U postgres"]
      interval: 5s
    x-forgeyard:
      backup: { type: postgres }
  web:
    image: ghcr.io/${t('moi')}/web:latest
    depends_on:
      db: { condition: service_healthy }
    x-forgeyard:
      expose: { port: 80 }
volumes:
  data:
`

function BindAccess({ readOnly, onChange, label }: { readOnly: boolean; onChange: (value: boolean) => void; label: string }) {
  return <div className="bind-access" role="group" aria-label={label}>
    <button type="button" aria-pressed={readOnly} onClick={() => onChange(true)}>RO<span>{t('Lecture seule')}</span></button>
    <button type="button" aria-pressed={!readOnly} onClick={() => onChange(false)}>RW<span>{t('Lecture / écriture')}</span></button>
  </div>
}

function BindHelper({ compose, setCompose, note }: { compose: string; setCompose: (c: string) => void; note?: string }) {
  const services = composeServices(compose)
  let mounts: ReturnType<typeof composeBinds> = []
  let parseError = ''
  try { mounts = composeBinds(compose) } catch (err) { parseError = errorMessage(err) }
  const [adding, setAdding] = useState(false)
  const [selected, setSelected] = useState('')
  const mountKey = (mount: ReturnType<typeof composeBinds>[number]) => JSON.stringify([mount.service, mount.source, mount.target])
  const active = mounts.find(mount => mountKey(mount) === selected) ?? mounts[0]
  const detailId = useId()
  const [service, setService] = useState('')
  const [source, setSource] = useState('')
  const [target, setTarget] = useState('')
  const [readOnly, setReadOnly] = useState(true)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const addButton = useRef<HTMLButtonElement>(null)
  const chosen = services.includes(service) ? service : (services.includes('app') ? 'app' : services[0] ?? '')
  const valid = chosen !== '' && source.trim().startsWith('/') && target.trim().startsWith('/')
  const showForm = adding || mounts.length === 0

  function add() {
    const next = addBindToCompose(compose, chosen, source.trim(), target.trim(), readOnly)
    if (next === null) {
      setError(t('Ajout impossible. Vérifiez le Compose et que la destination n’est pas déjà utilisée par ce service.'))
      return
    }
    setSelected(JSON.stringify([chosen, source.trim(), target.trim()]))
    setCompose(next); setSource(''); setTarget(''); setAdding(false); setError('')
    setMessage(t('Dossier ajouté à {service}. Le Compose est à jour.', { service: chosen }))
    requestAnimationFrame(() => addButton.current?.focus())
  }

  return <section className="bind-manager" aria-label="Bind mounts">
    <header className="bind-manager-head">
      <div><h3>{t('Dossiers du node')}</h3><p>{mounts.length === 0 ? t('Connectez un dossier à votre application.') : mounts.length > 1 ? t('{n} montages dans le Compose', { n: mounts.length }) : t('{n} montage dans le Compose', { n: mounts.length })}</p></div>

    </header>
    {parseError && <p className="error" role="alert">{parseError}</p>}
    <div className="bind-explorer">
      <aside className="bind-sidebar" aria-label={t('Dossiers montés')}>
        <div className="bind-sidebar-heading"><strong>{t('Dossiers')}</strong><span>{mounts.length}</span></div>
        <ul className="bind-folder-list" aria-label={t('Liste des dossiers')} tabIndex={0}>
          {mounts.map(mount => <li key={mountKey(mount)}><button type="button" aria-pressed={!showForm && active === mount} aria-controls={detailId} onClick={() => { setSelected(mountKey(mount)); setAdding(false); setError('') }}>
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v10H3Z" /></svg>
            <span><strong>{mount.target}</strong><small>{mount.service} · {mount.readOnly ? 'RO' : 'RW'}</small></span>
          </button></li>)}
        </ul>
        {mounts.length === 0 && <p className="muted">{t('Aucun dossier monté.')}</p>}
        <button ref={addButton} type="button" className="btn" disabled={!services.length} aria-controls={detailId} aria-expanded={showForm} onClick={() => { setAdding(true); setError('') }}>{t('Ajouter un dossier')}</button>
      </aside>
      <div className="bind-detail" id={detailId}>
      {!showForm && active && <>
        <div className="bind-mount-heading"><h4>{active.target}</h4><span className="bind-service">{active.service}</span></div>
        <dl className="bind-paths"><div><dt>{t('Sur le node')}</dt><dd><code>{active.source}</code></dd></div><div><dt>{t('Dans le conteneur')}</dt><dd><code>{active.target}</code></dd></div></dl>
        <div className="bind-permissions"><h4>{t('Permissions')}</h4><p>{t('Choisissez les droits du service sur ce dossier.')}</p>
          <BindAccess label={t('Accès de {source} dans {service}', { source: active.source, service: active.service })} readOnly={active.readOnly} onChange={value => {
            try { setCompose(changeComposeBind(compose, active, value)); setMessage(t('Accès modifié. Le Compose est à jour.')); setError('') } catch (err) { setError(errorMessage(err)) }
          }} />
        </div>
        <p className="bind-permission-note">{active.readOnly ? t('Le service peut lire les fichiers, sans les modifier.') : t('Le service peut lire, créer, modifier et supprimer les fichiers.')}</p>
        <div className="bind-detail-remove"><button type="button" className="bind-remove" aria-label={t('Supprimer {source} de {service}', { source: active.source, service: active.service })} onClick={() => {
          try { setCompose(changeComposeBind(compose, active, null)); setMessage(t('Montage retiré. Le dossier sur le node est conservé.')); setError(''); addButton.current?.focus() } catch (err) { setError(errorMessage(err)) }
        }}>{t('Supprimer le montage')}</button></div>
      </>}
    {showForm && services.length > 0 && <div className="bind-add-form">
      <h4>{mounts.length ? t('Nouveau montage') : t('Ajouter un premier dossier')}</h4>
      <label className="field"><span>{t('Service destinataire')}</span><select value={chosen} onChange={e => setService(e.target.value)}>{services.map(name => <option key={name}>{name}</option>)}</select></label>
      <div className="bind-add-paths">
        <label className="field"><span>{t('Dossier sur le node')}</span><input className="mono" value={source} onChange={e => setSource(e.target.value)} placeholder={t('/volume1/Vidéos')} spellCheck={false} /><small>{t('Chemin absolu d’un dossier existant.')}</small></label>
        <label className="field"><span>{t('Destination dans le conteneur')}</span><input className="mono" value={target} onChange={e => setTarget(e.target.value)} placeholder="/videos" spellCheck={false} /><small>{t('Chemin utilisé par votre application.')}</small></label>
      </div>
      <div><span className="bind-access-label">{t('Accès au dossier')}</span><BindAccess label={t('Accès du nouveau montage')} readOnly={readOnly} onChange={setReadOnly} /></div>
      <div className="bind-add-actions">{mounts.length > 0 && <button type="button" className="btn" onClick={() => { setAdding(false); setError('') }}>{t('Annuler')}</button>}<button type="button" className="btn btn-primary" disabled={!valid || !!parseError} onClick={add}>{t('Ajouter le montage')}</button></div>
    </div>}
      </div>
    </div>
    {services.length === 0 && !parseError && <p className="muted">{t('Ajoutez d’abord un service dans le Compose.')}</p>}
    {error && <p className="error" role="alert">{error}</p>}
    {message && <p className="bind-feedback" role="status">{message}</p>}
    <p className="bind-manager-note">{note ?? t('Le Compose est mis à jour automatiquement. Les accès seront soumis à l’approbation du superadmin.')}</p>
  </section>
}

/** The host folders the Compose mounts, read from the file itself; one service at a time when one is picked. */
function StackBinds({
  binds,
  chosen,
  onChoose,
}: {
  binds: { service: string; source: string; target: string; readOnly: boolean }[]
  chosen: string
  onChoose: (service: string) => void
}) {
  const services = [...new Set(binds.map((b) => b.service))]
  const service = services.includes(chosen) ? chosen : ''
  const shown = service ? binds.filter((b) => b.service === service) : binds
  return (
    <section className="bind-card" aria-label={t('Dossiers du node')}>
      <div className="bind-card-head">
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
        </svg>
        <div>
          <strong>{t('Dossiers du node')}</strong>
          <span>{binds.length === 0 ? t('Aucun dossier de l’hôte monté') : binds.length === 1 ? t('1 dossier monté dans ce Compose') : t('{n} dossiers montés dans ce Compose', { n: binds.length })}</span>
        </div>
      </div>
      {binds.length === 0 ? (
        <p className="bind-empty muted">{t('Ce projet ne monte aucun chemin de l’hôte : rien à approuver pour ce Compose. Les volumes nommés restent visibles dans l’aperçu, à droite.')}</p>
      ) : (
        <>
          <label className="bind-node">
            <span>{t('Service')}</span>
            <select value={service} onChange={(e) => onChoose(e.target.value)}>
              <option value="">{t('Tous les services')}</option>
              {services.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          </label>
          {shown.map((b, i) => (
            <div className="bind-row" key={`${b.service}-${b.source}-${b.target}-${i}`}>
              <span>
                <code>{b.source}</code>
                <small>{t('service {name}', { name: b.service })}</small>
              </span>
              <code>{b.target}</code>
              <span className="bind-mode">{b.readOnly ? t('Lecture seule') : t('Lecture et écriture')}</span>
            </div>
          ))}
        </>
      )}
    </section>
  )
}

function ProjectBindChangeModal({ stack, admin, superadmin, onClose, onSubmitted, onRevoked }: { stack: Stack; admin?: boolean; superadmin?: boolean; onClose: () => void; onSubmitted: (id: number) => void; onRevoked: () => void }) {
  const [nodes, setNodes] = useState<BindNode[]>([])
  const [nodeId, setNodeId] = useState(stack.nodeId)
  const [compose, setCompose] = useState(stack.compose ?? '')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => { api.bindNodes().then(setNodes, (err) => setError(errorMessage(err))) }, [])
  async function submit(e: FormEvent) {
    e.preventDefault(); setBusy(true); setError('')
    try {
      const request = await api.createBindChangeRequest({ change: { resourceId: stack.id, resourceType: 'stack', nodeId, stack: { name: stack.name, compose, registry: { server: stack.registry?.server ?? '', username: stack.registry?.username ?? '', password: '' } } } })
      onSubmitted(request.id)
    } catch (err) { setError(errorMessage(err)); setBusy(false) }
  }
  const revoked = stack.services.some((service) => service.bindMounts?.length && !service.bindAuthorized)
  async function revoke() {
    setBusy(true); setError('')
    try { await api.revokeStackBinds(stack.id); onRevoked() } catch (err) { setError(errorMessage(err)); setBusy(false) }
  }
  return <Modal wide title={t('Dossiers de {name}', { name: stack.name })} subtitle={revoked ? t('L’autorisation est révoquée. Demandez explicitement de nouveaux accès pour les rétablir.') : t('Le Compose et les accès actifs restent en place jusqu’à validation des modifications.')} onClose={onClose} onSubmit={submit}>
    <label className="field"><span>{t('Node des chemins')}</span><select value={nodeId} onChange={(e)=>setNodeId(Number(e.target.value))}>{nodes.map((n)=><option key={n.id} value={n.id}>{n.name} · {n.online ? t('en ligne') : t('hors ligne')}</option>)}</select></label>
    <BindHelper compose={compose} setCompose={setCompose} note={t('Les modifications sont inscrites automatiquement dans le Compose. Elles seront appliquées après approbation de la demande.')} />
    <details className="field"><summary>{t('Voir ou modifier le Compose')}</summary><label className="field"><span>{t('Compose de la demande')}</span><textarea className="mono compose-editor" rows={12} value={compose} onChange={(e)=>setCompose(e.target.value)} required /></label></details>
    <p className="muted">{t('Conservez les volumes nommés. Les chemins hôtes ne sont pas copiés lors d’un changement de node.')}</p>
    {error && <p className="error" role="alert">{error}</p>}
    {(admin || superadmin) && stack.services.some((service) => service.bindMounts?.length && service.bindAuthorized) && <button type="button" className="btn danger" disabled={busy} onClick={revoke}>{t('Révoquer les bind mounts du projet')}</button>}
    <button type="submit" className="btn btn-primary" disabled={busy || !nodeId}>{busy ? t('Envoi…') : superadmin ? t('Valider les accès') : t('Soumettre au superadmin')}</button>
  </Modal>
}

/** A project's picture: the one it was given, else the logos of its first services, overlapping. */
export function ProjectLogo({
  project,
  size,
}: {
  project: { name: string; logo: Stack['logo']; services: { id: number; name: string; logo: App['logo'] }[] }
  size: number
}) {
  if (project.logo.mode !== 'auto') return <AppLogo url={project.logo.url} color={project.logo.color} name={project.name} size={size} />
  const small = Math.round(size * 0.68)
  return (
    <span className="project-logo" style={{ width: size, height: size }} aria-hidden="true">
      {project.services.slice(0, 2).map((a) => (
        <AppLogo key={a.id} url={a.logo.url} color={a.logo.color} name={a.name} size={small} />
      ))}
      {project.services.length === 0 && <AppLogo name={project.name} size={small} />}
    </span>
  )
}

/** kept: a saved variable whose value the form never received; it stays as it is unless a value is typed. */
type EnvVar = { key: string; value: string; reveal?: boolean; kept?: boolean }

const secretName = /SECRET|PASSWORD|TOKEN|KEY|DATABASE_URL/i

/**
 * The variables as a list of names, complete, and the one picked below or beside it, with all the room for its
 * name and value. The value of a secret is hidden until it is edited or the eye is clicked.
 */
function EnvEditor({ env, setEnv, missing, requiredNames }: { env: EnvVar[]; setEnv: (e: EnvVar[]) => void; missing: { name: string; required: boolean }[]; requiredNames: string[] }) {
  const [sel, setSel] = useState(0)
  const [copied, setCopied] = useState(false)
  const requiredHintId = useId()
  const nameArea = useRef<HTMLTextAreaElement>(null)
  const valueArea = useRef<HTMLTextAreaElement>(null)
  const i = Math.min(sel, env.length - 1)
  const v = env[i] as EnvVar | undefined
  const secret = !!v && secretName.test(v.key) && v.value !== ''
  const requiredEmpty = (variable: EnvVar) => !variable.kept && requiredNames.includes(variable.key.trim()) && variable.value === ''
  const valueRequired = !!v && requiredNames.includes(v.key.trim())
  const valueMissing = !!v && requiredEmpty(v)

  useEffect(() => {
    for (const area of [nameArea.current, valueArea.current]) {
      if (!area) continue
      area.style.height = 'auto'
      area.style.height = `${area.scrollHeight + 2}px`
    }
  }, [i, v?.key, v?.value])

  const patch = (p: Partial<EnvVar>) => setEnv(env.map((x, j) => (j === i ? { ...x, ...p, ...(p.value !== undefined ? { kept: false } : {}) } : x)))
  const add = (key: string) => {
    setEnv([...env, { key, value: '' }])
    setSel(env.length)
  }
  const line = (e: string) => e.replace(/\n/g, '')

  return (
    <div className="env-list">
      {v && (
        <div className="env-split">
          <div className="env-names" role="listbox" aria-label="Variables">
            {env.map((x, j) => (
              <button key={j} type="button" role="option" aria-selected={j === i} aria-label={requiredEmpty(x) ? t('{name}, obligatoire : valeur manquante', { name: x.key }) : undefined} className={`env-name ${j === i ? 'on' : ''} ${requiredEmpty(x) ? 'env-name-required' : ''}`} onClick={() => setSel(j)}>
                {x.key || <span className="muted">{t('(sans nom)')}</span>}
              </button>
            ))}
          </div>
          <div className="env-detail">
            <label>
              <small className="muted">{t('Nom')}</small>
              <textarea ref={nameArea} rows={1} aria-label={t('Nom de la variable')} value={v.key} readOnly={v.kept} spellCheck={false} placeholder={t('NOM')} onChange={(e) => patch({ key: line(e.target.value) })} onKeyDown={(e) => e.key === 'Enter' && e.preventDefault()} />
            </label>
            <label>
              <small className={valueMissing ? 'text-down' : 'muted'}>{t('Valeur')}{valueRequired ? ` · ${t('obligatoire')}` : ''}</small>
              <textarea
                ref={valueArea}
                rows={2}
                aria-label={t('Valeur')}
                aria-required={valueRequired || undefined}
                aria-invalid={valueMissing || undefined}
                aria-describedby={valueMissing ? requiredHintId : undefined}
                className={secret && !v.reveal ? 'env-masked' : ''}
                value={v.value}
                spellCheck={false}
                placeholder={v.kept ? t('inchangée') : t('valeur')}
                onFocus={() => v.reveal === undefined && secret && patch({ reveal: true })}
                onChange={(e) => patch({ value: line(e.target.value) })}
                onKeyDown={(e) => e.key === 'Enter' && e.preventDefault()}
              />
              {valueMissing && <small id={requiredHintId} className="text-down">{t('Cette variable est obligatoire : renseignez une valeur.')}</small>}
            </label>
            <span className="env-tools">
              {v.value !== '' && (
                <button
                  type="button"
                  className="btn btn-small"
                  onClick={() => {
                    navigator.clipboard?.writeText(v.value)
                    setCopied(true)
                    setTimeout(() => setCopied(false), 1500)
                  }}
                >
                  {copied ? t('Copié') : t('Copier la valeur')}
                </button>
              )}
              {secret && (
                <button type="button" className="btn btn-small" onClick={() => patch({ reveal: !v.reveal })}>
                  {v.reveal ? t('Masquer') : t('Afficher')}
                </button>
              )}
              <button
                type="button"
                className="btn btn-small"
                onClick={() => {
                  setEnv(env.filter((_, j) => j !== i))
                  setSel(Math.max(0, i - 1))
                }}
              >
                {t('Retirer')}
              </button>
            </span>
          </div>
        </div>
      )}
      {missing.length > 0 && (
        <span className="chips-row">
          {missing.map((m) => (
            <button
              key={m.name}
              type="button"
              className={`chip mono ${m.required ? 'chip-required' : ''}`}
              title={m.required ? t('Obligatoire : le compose n’a pas de valeur par défaut') : t('Facultatif : le compose a une valeur par défaut')}
              onClick={() => add(m.name)}
            >
              + {m.name}
            </button>
          ))}
        </span>
      )}
      {(missing.some((m) => m.required) || env.some(requiredEmpty)) && <small className="text-down">{t('En rouge : variables obligatoires encore à renseigner, sans valeur par défaut dans le Compose.')}</small>}
      <div>
        <button type="button" className="btn btn-dashed btn-small" onClick={() => add('')}>
          {t('+ Ajouter une variable')}
        </button>
      </div>
    </div>
  )
}

/** A project in the app list: its state, address, and one line per app. */
export function ProjectCard({ project: p, admin }: { project: Stack; admin: boolean }) {
  const st = projectStates[p.state] ?? { label: p.state, tone: '' }
  return (
    <a href={`#/projects/${p.id}`} className={`app-card project-card ${st.tone === 'down' ? 'app-card-down' : ''}`}>
      <span className="app-card-head">
        <ProjectLogo project={p} size={44} />
        <span className="app-card-title">
          <strong>{p.name}</strong>
          <span className="muted">
            {t('projet')} · {p.services.length > 1 ? t('{n} apps', { n: p.services.length }) : t('{n} app', { n: p.services.length })}
            {admin ? ` · ${p.ownerName}` : ''}
          </span>
        </span>
        <span className="app-card-state">
          <Dot tone={st.tone} />
          {st.label}
        </span>
      </span>
      <span className={p.url ? 'app-card-url' : 'muted app-card-meta'}>{p.url?.replace(/^https?:\/\//, '') ?? t('aucun service exposé')}</span>
      <span className="project-card-services">
        {p.services.slice(0, 5).map((a) => (
          <span key={a.id} className="project-card-service">
            <Dot tone={appTone(a)} />
            <span>
              {a.service} <span className="muted">· {kindLabels[a.kind] ?? a.kind}</span>
            </span>
            <span className="muted">{stateText(a)}</span>
          </span>
        ))}
        {p.services.length > 5 && <span className="muted">{t('et {n} autres', { n: p.services.length - 5 })}</span>}
      </span>
    </a>
  )
}

/**
 * The variables a compose file uses: ${VAR}, ${VAR:-…} and $VAR, not $$. A variable is required unless every
 * use gives it a default (:-, -) or only tests it (:+, +): without a value, the project is refused.
 */
function usedVariables(compose: string): { name: string; required: boolean }[] {
  const out = new Map<string, boolean>()
  for (const m of compose.matchAll(/(?<!\$)\$(?:\{([A-Za-z_][A-Za-z0-9_]*)(:?[-+])?|([A-Za-z_][A-Za-z0-9_]*))/g)) {
    const name = m[1] ?? m[3]
    out.set(name, (out.get(name) ?? false) || !m[2])
  }
  return [...out].map(([name, required]) => ({ name, required })).sort((x, y) => Number(y.required) - Number(x.required))
}

export const kindLabels: Record<string, string> = {
  get web() { return t('exposé') },
  get service() { return t('privé') },
  job: 'job',
  sandbox: 'sandbox',
}

export function ProjectFormModal({
  stack,
  admin,
  superadmin,
  onClose,
  onSaved,
  onSource,
  onRequest,
}: {
  stack?: Stack
  admin?: boolean
  superadmin?: boolean
  onClose: () => void
  onSaved: (s: Stack) => void
  // onSource: another source picked in Nouvelle app, which then shows its own form.
  onSource?: (s: Source) => void
  onRequest?: (id: number) => void
}) {
  const [name, setName] = useState(stack?.name ?? '')
  const [compose, setCompose] = useState(stack?.compose ?? '')
  const [env, setEnv] = useState<EnvVar[]>((stack?.envKeys ?? []).map((key) => ({ key, value: '', kept: true })))
  // A private registry the images come from; the saved password never comes back, so it is kept unless retyped.
  const [registry, setRegistry] = useState({ server: stack?.registry?.server ?? '', username: stack?.registry?.username ?? '', password: '' })
  const [registryTouched, setRegistryTouched] = useState(false)
  const [registryOpen, setRegistryOpen] = useState(!!stack?.registry)
  // The service whose host folders the edit form shows; empty lists them all.
  const [bindService, setBindService] = useState('')
  const editRegistry = (patch: Partial<typeof registry>) => {
    setRegistry({ ...registry, ...patch })
    setRegistryTouched(true)
  }
  const [preview, setPreview] = useState<StackPreview | null>(null)
  const [errors, setErrors] = useState<ComposeError[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [choices, setChoices] = useState<NodeChoice[]>([])
  const [nodeId, setNodeId] = useState(0)
  const [bindNodes, setBindNodes] = useState<BindNode[]>([])
  // The folders of the node the Compose mounts: found in the file itself, they make the creation a request.
  const binds = (!stack && preview?.binds) || []
  const useBindMounts = binds.length > 0
  const [domain, setDomain] = useState('')
  const [flowStep, setFlowStep] = useState(0)
  const [adaptationNeeded, setAdaptationNeeded] = useState(false)
  const [portCandidates, setPortCandidates] = useState<ComposePortCandidate[]>([])
  const [exposeChoice, setExposeChoice] = useState('')
  const [adaptedCompose, setAdaptedCompose] = useState('')
  const [adaptedPreview, setAdaptedPreview] = useState<StackPreview | null>(null)
  const [adaptedErrors, setAdaptedErrors] = useState<ComposeError[]>([])
  const [adaptChecking, setAdaptChecking] = useState(false)
  const [adaptError, setAdaptError] = useState('')
  const [adaptBusy, setAdaptBusy] = useState(false)
  const editor = useRef<HTMLTextAreaElement>(null)

  useEffect(() => {
    api.instance().then((i) => setDomain(i.appsDomain ?? ''), () => {})
    if (stack || !admin) return
    api.nodeChoices().then((c) => {
      setChoices(c)
    }, () => {})
  }, [admin, stack])

  useEffect(() => {
    if (!useBindMounts || stack) return
    api.bindNodes().then((nodes) => {
      setBindNodes(nodes)
      setNodeId((current) => (nodes.some((n) => n.id === current) ? current : nodes.find((n) => n.online)?.id || nodes[0]?.id || 0))
    }, (err) => setError(errorMessage(err)))
  }, [useBindMounts, stack])

  const vars = Object.fromEntries(env.filter((v) => v.key.trim() && !v.kept).map((v) => [v.key.trim(), v.value]))
  const keep = env.filter((v) => v.key.trim() && v.kept).map((v) => v.key.trim())
  const varsKey = JSON.stringify([vars, keep])
  // Checked as it is typed, once typing pauses.
  useEffect(() => {
    if (!compose.trim()) {
      setPreview(null)
      setErrors([])
      return
    }
    const timer = setTimeout(() => {
      api.validateStack({ name: stack?.name ?? (name.trim() || 'projet'), compose, env: vars, keepEnv: keep, stackId: stack?.id }).then(
        (p) => {
          setPreview(p)
          setErrors(p.errors)
        },
        () => {},
      )
    }, 400)
    return () => clearTimeout(timer)
  }, [compose, varsKey, name])

  useEffect(() => {
    if (!adaptedCompose) return
    setAdaptChecking(true)
    const timer = setTimeout(() => {
      api.validateStack({ name: name.trim() || 'projet', compose: adaptedCompose, env: vars }).then((p) => {
        setAdaptedPreview(p)
        setAdaptedErrors(p.errors)
        setAdaptChecking(false)
      }, () => setAdaptChecking(false))
    }, 300)
    return () => clearTimeout(timer)
  }, [adaptedCompose, varsKey, name])

  const variables = usedVariables(compose)
  const missing = variables.filter((v) => !(v.name in vars) && !keep.includes(v.name))
  const requiredNames = variables.filter((v) => v.required).map((v) => v.name)
  const requiredMissing = requiredNames.filter((name) => !vars[name] && !keep.includes(name))
  // Variables are filled at the "Configurer le projet" step: their errors wait until then.
  const fileErrors = errors.filter((e) => !missing.some((m) => e.message.includes(m.name)))

  function goToLine(line: number) {
    const ta = editor.current
    if (!ta || line < 1) return
    const lines = compose.split('\n')
    const start = lines.slice(0, line - 1).reduce((n, l) => n + l.length + 1, 0)
    ta.focus()
    ta.setSelectionRange(start, start + (lines[line - 1]?.length ?? 0))
    ta.scrollTop = Math.max(0, (line - 4) * 20)
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!stack && flowStep < 3) {
      if (flowStep === 2) setFlowStep(3)
      return
    }
    setBusy(true)
    setError('')
    try {
      const login = registryTouched || (!stack && registry.server.trim()) ? registry : undefined
      if (!stack && useBindMounts) {
        const request = await api.createBindRequest({ nodeId, bindMounts: [], stack: { name, compose, env: vars, registry: login } })
        if (request.status === 'created' && request.stackId) onSaved(await api.stack(request.stackId))
        else onRequest?.(request.id)
        return
      }
      const saved = stack ? await api.updateStack(stack.id, { compose, env: vars, keepEnv: keep, registry: login }) : await api.createStack({ name, compose, env: vars, nodeId: nodeId || undefined, registry: login })
      onSaved(saved)
    } catch (err) {
      if (err instanceof ApiError && err.composeErrors) setErrors(err.composeErrors)
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  async function analyzeCompose() {
    setAdaptBusy(true)
    setAdaptError('')
    try {
      const result = await api.adaptStackPorts({ compose })
      if (result.error) throw new Error(result.error)
      setPortCandidates(result.candidates ?? [])
      setExposeChoice('')
      setAdaptedCompose('')
      setAdaptedPreview(null)
      setAdaptedErrors([])
      // Compose files without published ports are already compatible: skip the
      // adaptation review and continue straight to resource configuration.
      const adaptationNeeded = (result.candidates ?? []).length > 0
      setFlowStep(adaptationNeeded ? 1 : 2)
      setAdaptationNeeded(adaptationNeeded)
    } catch (err) {
      setAdaptError(errorMessage(err))
    } finally {
      setAdaptBusy(false)
    }
  }

  async function prepareAdaptation() {
    setAdaptBusy(true)
    setAdaptError('')
    try {
      const [service = '', rawPort = ''] = exposeChoice.split(':')
      const result = await api.adaptStackPorts({ compose, apply: true, exposeService: service, exposePort: Number(rawPort) || 0 })
      if (result.error || !result.compose) throw new Error(result.error || t('Impossible de produire le Compose adapté'))
      setAdaptedCompose(result.compose)
      setAdaptChecking(true)
      const checked = await api.validateStack({ name: name.trim() || 'projet', compose: result.compose, env: vars })
      setAdaptedErrors(checked.errors)
      setAdaptedPreview(checked)
      setAdaptChecking(false)
    } catch (err) {
      setAdaptError(errorMessage(err))
      setAdaptChecking(false)
    } finally {
      setAdaptBusy(false)
    }
  }

  function acceptAdaptation() {
    setCompose(adaptedCompose)
    setFlowStep(2)
    setError('')
  }

  const shownName = stack?.name ?? (name.trim() || t('mon-projet'))
  const serviceList = (data: StackPreview | null) => data?.services.length ? (
    <ol className="stack-preview">
      {data.services.map((s) => (
        <li key={s.name}>
          <span className="stack-preview-head">
            <strong>{s.name}</strong>
            <span className={`badge ${s.kind === 'web' ? 'badge-accent' : ''}`}>{s.kind === 'web' ? t('exposé :{port}', { port: s.port ?? '' }) : kindLabels[s.kind]}</span>
            {s.backup && <span className="badge">pg_dump</span>}
          </span>
          <span className="mono muted">{s.image}</span>
          {s.mounts?.map((m, i) => (
            <span key={i} className={`muted preview-mount${m.kind === 'bind' ? ' preview-mount-host' : ''}`}>
              {m.kind === 'bind' ? t('Dossier') : t('Volume')}{' '}
              <span className="mono">{m.kind === 'bind' ? m.source : m.volume}</span> → <span className="mono">{m.target}</span>
              {m.readOnly ? ` · ${t('lecture seule')}` : ''}
            </span>
          ))}
          <span className="muted">{t('Mémoire : {n} Mo', { n: s.memoryMb ?? 512 })}{s.cpuReservation ? ` · ${t('{n} cœurs réservés', { n: formatNumber(s.cpuReservation) })}` : ''}</span>
          {s.kind === 'web' && domain && <span className="muted">→ {shownName}.{domain}</span>}
          {s.dependsOn.length > 0 && <span className="muted">{t('après {services}', { services: s.dependsOn.map((d) => d.service).join(', ') })}</span>}
        </li>
      ))}
    </ol>
  ) : <p className="muted aside-note">{t('Les services apparaîtront ici après validation.')}</p>

  const legacyAside = (
    <>
      <span className="aside-label">{t('Aperçu')}</span>
      {preview?.error && <p className="error">{preview.error}</p>}
      {serviceList(preview)}
      {!!preview?.volumes?.length && <dl className="aside-facts"><dt>{t('Volumes')}</dt><dd className="mono">{preview.volumes.join(', ')}</dd></dl>}
      {stack && <p className="muted aside-note">{t('Seuls les services modifiés sont redéployés.')}</p>}
      <span className="aside-spacer" />
      {error && <p className="error">{error}</p>}
      <button type="submit" className="btn btn-primary btn-block btn-big" disabled={busy || errors.length > 0}>
        {busy ? t('Envoi…') : t('Enregistrer et déployer')}
      </button>
      <button type="button" className="link-button aside-cancel" onClick={onClose} disabled={busy}>{t('Annuler')}</button>
    </>
  )

  // The final submit button has its own key: reusing the clicked review button would change its
  // type to submit before the browser handles that same click's default action.
  const wizardAside = (
    <>
      <span className="aside-label">{t('Création du projet')}</span>
      <ol className="compose-steps">
        {(adaptationNeeded ? [t('Importer et analyser'), t('Relire l’adaptation'), t('Configurer'), t('Confirmer')] : [t('Importer et analyser'), t('Configurer'), t('Confirmer')]).map((label, index) => {
          const step = !adaptationNeeded && index > 0 ? index + 1 : index
          return <li key={label} className={flowStep === step ? 'current' : flowStep > step ? 'done' : ''}>
            <span>{flowStep > step ? '✓' : index + 1}</span>{label}
          </li>
        })}
      </ol>
      {flowStep >= 2 && <div className="compose-aside-resources">
        <span className="aside-label">{t('Services et ressources')}</span>
        {serviceList(preview)}
        {!!preview?.volumes?.length && <p className="muted">{t('Volumes :')} <span className="mono">{preview.volumes.join(', ')}</span></p>}
      </div>}
      <div className="aside-spacer" />
      {adaptError && <p className="error">{adaptError}</p>}
      {error && <p className="error">{error}</p>}
      {flowStep === 0 ? (
        <button type="button" className="btn btn-primary btn-block btn-big" disabled={adaptBusy || !compose.trim()} onClick={analyzeCompose}>
          {adaptBusy ? t('Analyse…') : t('Analyser le Compose')}
        </button>
      ) : flowStep === 1 ? (
        <button type="button" className="btn btn-primary btn-block btn-big" disabled={adaptBusy || !!adaptedCompose} onClick={prepareAdaptation}>
          {adaptBusy ? t('Préparation…') : adaptedCompose ? t('Adaptation prête à relire') : t('Préparer l’adaptation')}
        </button>
      ) : flowStep === 2 ? (
        <button type="button" className="btn btn-primary btn-block btn-big" disabled={errors.length > 0 || !!preview?.error} onClick={() => setFlowStep(3)}>{t('Vérifier le récapitulatif')}</button>
      ) : (
        <button key="confirm-compose" type="submit" className="btn btn-primary btn-block btn-big" disabled={busy || errors.length > 0 || !!preview?.error || (useBindMounts && !nodeId)}>
          {busy ? t('Envoi…') : useBindMounts && !superadmin ? t('Envoyer la demande') : t('Confirmer et créer')}
        </button>
      )}
      {flowStep > 0 && flowStep < 3 && <button type="button" className="link-button aside-cancel" onClick={() => { setFlowStep(flowStep === 2 && !adaptationNeeded ? 0 : flowStep - 1); setAdaptedCompose(''); setAdaptError('') }}>{t('Retour')}</button>}
      <button type="button" className="link-button aside-cancel" onClick={onClose} disabled={busy}>{t('Annuler')}</button>
    </>
  )

  const wizard = (
    <>
      {flowStep === 0 && <>
        {onSource && <SourcePick source="compose" onPick={onSource} />}
        <label className="field">
          <span>{t('Nom du projet')}</span>
          <input value={name} onChange={(e) => setName(e.target.value.toLowerCase())} placeholder="shameless" required autoFocus pattern="[a-z0-9]([a-z0-9\-]{0,30}[a-z0-9])?" />
          <small>{t('Le service exposé prend ce nom de sous-domaine.')}</small>
        </label>
        <label className="field">
          <span>docker-compose.yml</span>
          <textarea ref={editor} className="mono compose-editor" value={compose} onChange={(e) => setCompose(e.target.value)} spellCheck={false} rows={16} required placeholder={composeExample()} aria-invalid={errors.length > 0} />
          <small>{t('Les règles locales analysent les ports et les ressources. Le fichier n’est pas enregistré avant ta confirmation.')}</small>
        </label>
        <BindHelper compose={compose} setCompose={setCompose} />
        {fileErrors.length > 0 && <ul className="compose-errors" aria-live="polite">{fileErrors.map((e, i) => <li key={i}>{e.line > 0 && <button type="button" className="link-button" onClick={() => goToLine(e.line)}>{t('ligne {n}', { n: e.line })}</button>}<span>{e.message}</span></li>)}</ul>}
      </>}
      {flowStep === 1 && <>
        <div className="compose-step-heading"><span className="aside-label">{t('Étape {step} sur {total}', { step: 2, total: 4 })}</span><h3>{t('Relire l’adaptation proposée')}</h3><p>{t('Les ports déclarés deviennent privés au projet. Choisis au plus un service à publier en HTTPS.')}</p></div>
        <div className="field">
          <span className="label">{t('Service web à publier')} <span className="muted">· {t('optionnel')}</span></span>
          <select value={exposeChoice} onChange={(e) => { setExposeChoice(e.target.value); setAdaptedCompose(''); setAdaptError('') }}>
            <option value="">{t('Aucun service exposé')}</option>
            {portCandidates.filter((c) => c.protocol === 'tcp').map((c, i) => <option key={`${c.service}-${c.target}-${i}`} value={`${c.service}:${c.target}`}>{c.service} · {t('port conteneur {port}', { port: c.target })}{c.published ? ` (${t('port hôte {port}', { port: c.published })})` : ''}</option>)}
          </select>
          <small>{t('Les autres services restent joignables entre eux par leur nom, sans port public.')}</small>
        </div>
        <div className="compose-change-list">
          <div><b>{portCandidates.length === 1 ? t('{n} port détecté', { n: 1 }) : t('{n} ports détectés', { n: portCandidates.length })}</b><p>{portCandidates.length ? portCandidates.map((c) => `${c.service} ${c.published ? `${c.published}:` : ''}${c.target}/${c.protocol}`).join(' · ') : t('Aucun port Compose à convertir.')}</p></div>
          <div><b>{t('Ce qui change')}</b><p>{t('Les publications machine sont retirées. Le service choisi reçoit')} <code>x-forgeyard.expose</code> {t('et une adresse HTTPS.')}</p></div>
        </div>
        {portCandidates.some((c) => c.protocol !== 'tcp') && <p className="compose-adapt-warning">{t('Les ports UDP ne peuvent pas être exposés par Forgeyard. Ils seront retirés du Compose adapté ; vérifie que ces services n’en dépendent pas.')}</p>}
        {adaptedCompose && <>
          <label className="field"><span className="label">{t('Compose adapté · aperçu modifiable')}</span><textarea className="mono compose-editor" value={adaptedCompose} onChange={(e) => { setAdaptedErrors([]); setAdaptChecking(true); setAdaptedCompose(e.target.value) }} rows={13} spellCheck={false} /></label>
          {adaptedErrors.length > 0 && <ul className="compose-errors">{adaptedErrors.map((e, i) => <li key={i}>{e.line > 0 && <span>{t('ligne {n}', { n: e.line })} · </span>}{e.message}</li>)}</ul>}
          {adaptChecking && <p className="muted">{t('Validation du Compose adapté…')}</p>}
          {adaptedErrors.length === 0 && <div className="compose-adapted-preview"><span className="aside-label">{t('Services et ressources · un seul récapitulatif')}</span>{serviceList(adaptedPreview)}{adaptedPreview?.volumes.length ? <p className="muted">{t('Volumes :')} <span className="mono">{adaptedPreview.volumes.join(', ')}</span></p> : null}</div>}
        </>}
      </>}
      {flowStep === 2 && <>
        <div className="compose-step-heading"><span className="aside-label">{adaptationNeeded ? t('Étape {step} sur {total}', { step: 3, total: 4 }) : t('Étape {step} sur {total}', { step: 2, total: 3 })}</span><h3>{t('Configurer le projet')}</h3><p>{t('Les services et volumes apparaissent une seule fois dans le récapitulatif à droite.')}</p></div>
        <label className="field"><span className="label">{t('Nom du projet')}</span><input value={name} onChange={(e) => setName(e.target.value.toLowerCase())} required pattern="[a-z0-9]([a-z0-9\-]{0,30}[a-z0-9])?" /></label>
        <div className="field"><span className="label">{t('Variables chiffrées')}</span><EnvEditor env={env} setEnv={setEnv} missing={missing} requiredNames={requiredNames} /></div>
        {!useBindMounts && <div className="field"><span className="label">Node</span><select value={nodeId} onChange={(e) => setNodeId(Number(e.target.value))}><option value={0}>{t('Choix recommandé automatiquement')}</option>{choices.map((c) => <option key={c.id} value={c.id}>{c.name}{roomLeft(c)}{c.recommended ? ` ${t('(recommandé)')}` : ''}</option>)}</select></div>}
        {useBindMounts && <section className="bind-card" aria-label={t('Dossiers du node')}>
          <div className="bind-card-head"><svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" /></svg><div><strong>{t('Dossiers du node')}</strong><span>{binds.length === 1 ? t('1 dossier trouvé dans le Compose') : t('{n} dossiers trouvés dans le Compose', { n: binds.length })}</span></div></div>
          {binds.map((b, i) => <div className="bind-row" key={i}><span><code>{b.source}</code><small>{t('service {name}', { name: b.service })}</small></span><code>{b.target}</code><span className="bind-mode">{b.readOnly ? t('Lecture seule') : t('Lecture et écriture')}</span></div>)}
          <label className="bind-node"><span>{t('Node qui héberge ces dossiers')}</span><select value={nodeId} onChange={(e) => setNodeId(Number(e.target.value))} required>{bindNodes.map((n) => <option key={n.id} value={n.id}>{n.name} · {n.online ? t('en ligne') : t('hors ligne')}</option>)}</select></label>
        </section>}
        {useBindMounts && <p className={`bind-note ${superadmin ? 'ok' : ''}`}>{superadmin ? t('Tu es superadmin : ces dossiers sont autorisés automatiquement, sans demande.') : t('Monter un dossier du node demande l’accord d’un superadmin. Le projet est créé quand il approuve, et tu suis la demande dans Support.')}</p>}
        <details className="field" open={registryOpen} onToggle={(e) => setRegistryOpen(e.currentTarget.open)}><summary>{t('Registry privé')} <span className="muted">{registry.server ? `· ${registry.server}` : `· ${t('facultatif')}`}</span></summary><div className="env-list"><input aria-label={t('Adresse du registry')} className="mono" value={registry.server} onChange={(e) => editRegistry({ server: e.target.value })} placeholder="ghcr.io" /><div className="env-row"><input aria-label={t('Identifiant')} value={registry.username} onChange={(e) => editRegistry({ username: e.target.value })} placeholder={t('identifiant')} autoComplete="off" /><input type="password" aria-label={t('Mot de passe ou token')} value={registry.password} onChange={(e) => editRegistry({ password: e.target.value })} placeholder="token" autoComplete="new-password" /></div><small>{t('Le token est chiffré avant l’enregistrement.')}</small></div></details>
        {errors.length > 0 && <ul className="compose-errors">{errors.map((e, i) => <li key={i}>{e.message}</li>)}</ul>}
      </>}
      {flowStep === 3 && <>
        <div className="compose-step-heading"><span className="aside-label">{adaptationNeeded ? t('Étape {step} sur {total}', { step: 4, total: 4 }) : t('Étape {step} sur {total}', { step: 3, total: 3 })}</span><h3>{t('Confirmer le projet')}</h3><p>{t('Vérifie les ressources avant la création.')}</p></div>
        <dl className="compose-confirm-facts"><dt>{t('Projet')}</dt><dd>{shownName}</dd><dt>Node</dt><dd>{(useBindMounts ? bindNodes : choices).find((c) => c.id === nodeId)?.name ?? t('Choix recommandé automatiquement')}</dd><dt>{t('Variables requises')}</dt><dd>{requiredMissing.length ? t('{n} à compléter', { n: requiredMissing.length }) : t('Complétées')}</dd>{useBindMounts ? <><dt>{t('Dossiers du node')}</dt><dd>{binds.map((b, i) => <div key={i}><code>{b.source}</code> → <code>{b.target}</code> · {b.readOnly ? t('lecture seule') : t('lecture et écriture')}</div>)}</dd><dt>{t('Autorisation')}</dt><dd>{superadmin ? t('Automatique (superadmin)') : t('À approuver par un superadmin')}</dd></> : null}<dt>{t('Registry privé')}</dt><dd>{registry.server || t('Aucun')}</dd></dl>
        <details className="field"><summary>{t('Relire le Compose final')}</summary><pre className="mono compose-final">{compose}</pre></details>
      </>}
    </>
  )

  if (stack) return <Modal title={t('Projet {name}', { name: stack.name })} onClose={onClose} onSubmit={submit} aside={legacyAside}>
    <label className="field"><span>docker-compose.yml</span><textarea ref={editor} className="mono compose-editor" value={compose} onChange={(e) => setCompose(e.target.value)} spellCheck={false} rows={20} required placeholder={composeExample()} aria-invalid={errors.length > 0} /></label>
    <StackBinds binds={preview?.binds ?? []} chosen={bindService} onChoose={setBindService} />
    <small className="muted">{t('Les dossiers du node ne se modifient pas ici : « Monter un dossier du node… » sur la page du projet envoie la demande au superadmin.')}</small>
    {errors.length > 0 && <ul className="compose-errors" aria-live="polite">{errors.map((e, i) => <li key={i}>{e.line > 0 && <button type="button" className="link-button" onClick={() => goToLine(e.line)}>{t('ligne {n}', { n: e.line })}</button>}<span>{e.message}</span></li>)}</ul>}
    <div className="field"><span>{t('Variables')} <span className="muted">· {t('chiffrées')}</span></span><EnvEditor env={env} setEnv={setEnv} missing={missing} requiredNames={requiredNames} />{!stack.role && env.some((v) => v.kept) && <div><button type="button" className="btn btn-small" onClick={async () => { try { const { env: values } = await api.stackEnv(stack.id); setEnv(env.map((v) => (v.kept ? { key: v.key, value: values[v.key] ?? '' } : v))) } catch (err) { setError(errorMessage(err)) } }}>{t('Afficher les valeurs')}</button></div>}<small className="muted">{t('Une valeur laissée vide sur une variable déjà enregistrée reste inchangée.')}</small></div>
    <details className="field" open={registryOpen} onToggle={(e) => setRegistryOpen(e.currentTarget.open)}><summary>{t('Registry privé')} <span className="muted">{registry.server ? `· ${registry.server}` : `· ${t('images publiques')}`}</span></summary><div className="env-list"><input aria-label={t('Adresse du registry')} className="mono" value={registry.server} onChange={(e) => editRegistry({ server: e.target.value })} placeholder="ghcr.io" /><div className="env-row"><input aria-label={t('Identifiant')} value={registry.username} onChange={(e) => editRegistry({ username: e.target.value })} placeholder={t('identifiant')} autoComplete="off" /><input type="password" aria-label={t('Mot de passe ou token')} value={registry.password} onChange={(e) => editRegistry({ password: e.target.value })} placeholder={stack.registry?.passwordSet ? t('inchangé') : 'token'} autoComplete="new-password" /></div></div></details>
  </Modal>

  return <Modal title={t('Nouvelle app · Docker Compose')} subtitle={t('Étapes guidées · aucune création avant confirmation')} onClose={onClose} onSubmit={submit} aside={wizardAside}>
    <ol className="compose-stepper">{(adaptationNeeded ? [t('Source'), t('Adaptation'), t('Ressources'), t('Confirmation')] : [t('Source'), t('Ressources'), t('Confirmation')]).map((label, index) => { const step = !adaptationNeeded && index > 0 ? index + 1 : index; return <li key={label} className={flowStep === step ? 'current' : flowStep > step ? 'done' : ''}><span>{flowStep > step ? '✓' : index + 1}</span>{label}</li> })}</ol>
    {wizard}
    {flowStep === 1 && adaptedCompose && adaptedErrors.length === 0 && !adaptChecking && <div className="compose-review-actions"><button type="button" className="link-button" onClick={() => { setAdaptedCompose(''); setFlowStep(0) }}>{t('Revenir au Compose source')}</button><button type="button" className="btn btn-primary" onClick={acceptAdaptation}>{t('Accepter cette adaptation')}</button></div>}
    {flowStep > 1 && <div className="compose-review-actions"><button type="button" className="link-button" onClick={() => setFlowStep(flowStep === 2 && !adaptationNeeded ? 0 : flowStep - 1)}>{t('← Étape précédente')}</button>{flowStep === 2 && <button type="button" className="btn btn-primary" disabled={errors.length > 0 || !!preview?.error} onClick={() => setFlowStep(3)}>{t('Continuer vers la confirmation →')}</button>}</div>}
  </Modal>
}

type StackTab = 'services' | 'logs' | 'volumes' | 'compose' | 'access'

export function ProjectDetail({
  stack,
  onChange,
  go,
  readOnly,
  admin,
  superadmin,
}: {
  stack: Stack
  onChange: () => void
  go: (path: string) => void
  readOnly?: boolean // another member's project, opened from their profile
  admin?: boolean
  superadmin?: boolean
}) {
  const [full, setFull] = useState<Stack | null>(null)
  const [tab, setTab] = useState<StackTab>('services')
  const [editing, setEditing] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [logsOf, setLogsOf] = useState(stack.services.find((s) => s.kind === 'web')?.id ?? stack.services[0]?.id)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [changingBinds, setChangingBinds] = useState(false)

  useEffect(() => {
    // The compose file and variables come with the project's own page only.
    if (readOnly) return
    api.stack(stack.id).then(setFull).catch((err) => setError(errorMessage(err)))
  }, [stack.id, stack.updatedAt, readOnly])

  async function run(action: () => Promise<unknown>) {
    setBusy(true)
    setError('')
    try {
      await action()
      onChange()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const st = projectStates[stack.state] ?? { label: stack.state, tone: '' }
  const running = stack.services.some((s) => s.running)
  const [redeploying, startRedeploy] = useRedeploy(stack.state === 'deploying')
  const [choosingLogo, setChoosingLogo] = useState(false)
  const failedJob = stack.services.find((s) => s.state === 'failed')
  // No role: the owner or an admin. A viewer only reads; a contributor runs and edits, without the owner's rights.
  const isOwner = !stack.role
  const canWrite = stack.role !== 'viewer'

  return (
    <div className="detail">
      <aside className="panel detail-side">
        <a href={readOnly ? `#/u/${stack.ownerId}` : '#/apps'} className="back-link">
          ← {readOnly ? stack.ownerName : t('Apps')}
        </a>
        <div className="detail-title">
          {readOnly || !canWrite ? (
            <ProjectLogo project={stack} size={52} />
          ) : (
            <button type="button" className="logo-button" onClick={() => setChoosingLogo(true)} aria-label={t('Changer le logo')} title={t('Changer le logo')}>
              <ProjectLogo project={stack} size={52} />
              <span className="logo-edit" aria-hidden="true">
                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z" />
                </svg>
              </span>
            </button>
          )}
          <div>
            <h1>{stack.name}</h1>
            <span className={`state-line state-${st.tone}`}>
              <Dot tone={st.tone} />
              {st.label}
            </span>
          </div>
        </div>
        {stack.url ? (
          <a className="btn btn-primary btn-block" href={stack.url} target="_blank" rel="noopener noreferrer">
            {t('Ouvrir {name}', { name: stack.url.replace(/^https?:\/\//, '') })}
          </a>
        ) : (
          <p className="hint">
            {readOnly ? t('Aucun service exposé.') : <>{t('Aucun service exposé : ajoutez')} x-forgeyard: {'{ expose: { port: 80 } }'} {t('au service à publier.')}</>}
          </p>
        )}
        {failedJob && (
          <div className="banner banner-down">
            <span className="dot dot-down" />
            <span>
              {t('Le job')} <strong>{failedJob.service}</strong> {t('a échoué : les services qui l’attendent ne démarrent pas.')}
              {readOnly ? null : (
                <>
                  {' '}
                  {t('Voir')}{' '}
                  <button type="button" className="link-button" onClick={() => (setLogsOf(failedJob.id), setTab('logs'))}>
                    {t('ses logs')}
                  </button>
                  {t(', corrigez, puis redéployez.')}
                </>
              )}
            </span>
          </div>
        )}
        <dl className="kv">
          {!readOnly && (
            <>
              <dt>Node</dt>
              <dd>{stack.nodeName}</dd>
              <dt>{t('Réseau')}</dt>
              <dd className="mono">forgeyard-stack-{stack.id}</dd>
            </>
          )}
          <dt>{t('Propriétaire')}</dt>
          <dd>
            <OwnerChip id={stack.ownerId} name={stack.ownerName} />
          </dd>
          <dt>{t('Modifiée')}</dt>
          <dd>{since(stack.updatedAt)}</dd>
        </dl>
        {error && <p className="error">{error}</p>}
        {!readOnly && stack.role && (
          <p className="muted">
            <RoleBadge role={stack.role} /> {canWrite ? t('Vous pouvez le déployer et le configurer.') : t('Vous le consultez en lecture seule.')}
          </p>
        )}
        {!readOnly && canWrite && (
          <>
            <div className="detail-actions">
              {running ? (
                <>
                  <button type="button" className="btn" disabled={busy} onClick={() => run(() => api.stackAction(stack.id, 'stop'))}>
                    {t('Arrêter')}
                  </button>
                  <button
                    type="button"
                    className={`btn ${redeploying ? 'btn-busy' : ''}`}
                    aria-busy={redeploying}
                    disabled={busy || redeploying}
                    title={t('Recrée tous les services (images téléchargées à nouveau) et relance les jobs')}
                    onClick={() => {
                      startRedeploy()
                      run(() => api.stackAction(stack.id, 'redeploy'))
                    }}
                  >
                    {t('Redéployer')}
                  </button>
                </>
              ) : (
                <button type="button" className="btn btn-primary detail-actions-wide" disabled={busy} onClick={() => run(() => api.stackAction(stack.id, 'start'))}>
                  {t('Démarrer')}
                </button>
              )}
              <button type="button" className="btn detail-actions-wide" disabled={busy || !full} onClick={() => setEditing(true)}>
                {t('Modifier le compose')}
              </button>
              {(isOwner || admin || superadmin) && <button type="button" className="btn detail-actions-wide" disabled={busy || !full} onClick={() => setChangingBinds(true)}>{!stack.services.some((service) => service.bindMounts?.length) ? t('Monter un dossier du node…') : t('Gérer les dossiers du node')}</button>}
            </div>
            {changingBinds && full && <ProjectBindChangeModal stack={full} admin={admin} superadmin={superadmin} onClose={() => setChangingBinds(false)} onRevoked={() => { setChangingBinds(false); onChange() }} onSubmitted={(id) => { setChangingBinds(false); go(`support/bind/${id}`) }} />}
            {isOwner && (
              <button type="button" className="link-button danger-link" disabled={busy} onClick={() => setDeleting(true)}>
                {t('Supprimer le projet…')}
              </button>
            )}
          </>
        )}
      </aside>

      <main className="detail-main">
        {readOnly ? (
          <ServiceList services={stack.services} readOnly />
        ) : (
          <>
            <div className="segmented" role="tablist" aria-label={t('Vues du projet')}>
              {(
                [
                  ['services', t('Apps du projet')],
                  ['logs', t('Logs')],
                  ['volumes', t('Volumes et sauvegardes')],
                  ...(canWrite ? ([['compose', 'Compose']] as const) : []),
                  ['access', t('Accès')],
                ] as const
              ).map(([value, text]) => (
                <button key={value} type="button" role="tab" aria-selected={tab === value} className={tab === value ? 'on' : ''} onClick={() => setTab(value)}>
                  {text}
                </button>
              ))}
            </div>
            {tab === 'services' && <ServiceList services={stack.services} />}
            {tab === 'logs' && (
              <>
                <div className="chips-row" role="group" aria-label={t('Service')}>
                  {stack.services.map((s) => (
                    <button key={s.id} type="button" className={`chip ${logsOf === s.id ? 'on' : ''}`} onClick={() => setLogsOf(s.id)}>
                      <Dot tone={appTone(s)} />
                      {s.service}
                    </button>
                  ))}
                </div>
                {logsOf ? <Logs key={logsOf} url={`/api/apps/${logsOf}/logs`} /> : null}
              </>
            )}
            {tab === 'volumes' && <VolumeList stack={stack} onChange={onChange} />}
            {tab === 'compose' && full && (
              <div className="panel compose-view">
                <pre className="mono">{full.compose}</pre>
                {full.envKeys && full.envKeys.length > 0 && (
                  <p className="muted">
                    {t('Variables :')} <span className="mono">{full.envKeys.join(', ')}</span>
                  </p>
                )}
              </div>
            )}
            {tab === 'access' && <Access kind="stacks" id={stack.id} name={stack.name} owner={isOwner} onTransferred={() => go('apps')} />}
          </>
        )}
      </main>

      {editing && full && (
        <ProjectFormModal
          stack={full}
          onClose={() => setEditing(false)}
          onSaved={(s) => {
            setFull(s)
            setEditing(false)
            onChange()
          }}
        />
      )}
      {choosingLogo && (
        <LogoChooser
          name={stack.name}
          logo={stack.logo}
          autoPreview={<ProjectLogo project={{ ...stack, logo: { mode: 'auto' } }} size={48} />}
          autoText={t('Les logos des premiers services du projet.')}
          save={(body) => api.setStackLogo(stack.id, body)}
          onClose={() => setChoosingLogo(false)}
          onSaved={() => {
            setChoosingLogo(false)
            onChange()
          }}
        />
      )}
      {deleting && <DeleteStack stack={stack} onClose={() => setDeleting(false)} onDeleted={() => (onChange(), go('apps'))} />}
    </div>
  )
}

function ServiceList({ services, readOnly }: { services: App[]; readOnly?: boolean }) {
  return (
    <ol className="panel stack-services">
      {services.map((s) => (
        <li key={s.id}>
          <Dot tone={appTone(s)} />
          <span className="stack-service-main">
            <span className="stack-preview-head">
              {readOnly ? (
                <strong>{s.service}</strong>
              ) : (
                <a href={`#/apps/${s.id}`}>
                  <strong>{s.service}</strong>
                </a>
              )}
              <span className={`badge ${s.kind === 'web' ? 'badge-accent' : ''}`}>{s.kind === 'web' ? t('exposé :{port}', { port: s.port ?? '' }) : kindLabels[s.kind]}</span>
            </span>
            <span className="mono muted">{s.image}</span>
            {s.waitingFor && <span className="state-warn">{s.state === 'waiting' ? t('Attend : {what}', { what: s.waitingFor }) : t('Nouvelle version en attente : {what}', { what: s.waitingFor })}</span>}
            {s.error && <span className="state-down">{s.error}</span>}
            <HostAccessProblems app={s} />
          </span>
          <span className={`stack-service-state state-${appTone(s)}`}>{stateText(s)}</span>
        </li>
      ))}
    </ol>
  )
}

function DeleteStack({ stack, onClose, onDeleted }: { stack: Stack; onClose: () => void; onDeleted: () => void }) {
  const [volumes, setVolumes] = useState(false)
  const [confirm, setConfirm] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    try {
      await api.deleteStack(stack.id, volumes)
      onDeleted()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }
  return (
    <Modal
      title={t('Supprimer le projet {name}', { name: stack.name })}
      onClose={onClose}
      onSubmit={submit}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose} disabled={busy}>
            {t('Annuler')}
          </button>
          <button type="submit" className="btn btn-danger" disabled={busy || (volumes && confirm !== stack.name)}>
            {busy ? t('Suppression…') : t('Supprimer')}
          </button>
        </>
      }
    >
      <p>
        {t('Ses {n} apps, leurs conteneurs, leur enregistrement DNS et le réseau du projet sont supprimés. Les sauvegardes déjà faites restent sur le stockage.', { n: stack.services.length })}
      </p>
      {stack.volumes.length > 0 && (
        <>
          <label className="check">
            <input type="checkbox" checked={volumes} onChange={(e) => setVolumes(e.target.checked)} />
            <span>
              {t('Supprimer aussi ses volumes et leurs données')}
              <small>{stack.volumes.map((v) => v.name).join(', ')}</small>
            </span>
          </label>
          {volumes ? (
            <label className="field">
              <span>{t('Tapez « {name} » pour confirmer', { name: stack.name })}</span>
              <input value={confirm} onChange={(e) => setConfirm(e.target.value)} autoFocus />
            </label>
          ) : (
            <p className="muted">{t('Sans cocher, les volumes restent sur le node {node}.', { node: stack.nodeName })}</p>
          )}
        </>
      )}
      {error && <p className="error">{error}</p>}
    </Modal>
  )
}

function VolumeList({ stack, onChange }: { stack: Stack; onChange: () => void }) {
  if (stack.volumes.length === 0)
    return <div className="empty-state">{t('Aucun volume : déclarez-en sous volumes: et montez-les dans un service pour garder ses données.')}</div>
  return (
    <div className="volume-cards">
      {stack.volumes.map((v) => (
        <VolumeCard key={v.name} of={{ kind: 'stacks', id: stack.id }} role={stack.role} volume={v} onChange={onChange} />
      ))}
    </div>
  )
}

/** The volumes of an app outside projects, and their backups. */
export function AppVolumes({ app, onChange }: { app: App; onChange: () => void }) {
  const [volumes, setVolumes] = useState<StackVolume[] | null>(null)
  const [error, setError] = useState('')
  const load = () =>
    api.appVolumes(app.id).then(
      (v) => {
        setVolumes(v)
        setError('')
      },
      (err) => setError(errorMessage(err)),
    )
  // Backups and restores run in the background: followed while the tab is open.
  useEffect(() => {
    load()
    const timer = setInterval(load, 3000)
    return () => clearInterval(timer)
  }, [app.id])
  return (
    <div className="volume-cards">
      {error && <p className="error">{error}</p>}
      {volumes?.map((v) => (
        <VolumeCard key={v.name} of={{ kind: 'apps', id: app.id }} role={app.role} volume={v} onChange={() => (load(), onChange())} />
      ))}
    </div>
  )
}

const dateTime = (unix: number) => formatDateTime(unix, { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })

function VolumeCard({ of, role, volume: v, onChange }: { of: BackupOwner; role?: AccessRole; volume: StackVolume; onChange: () => void }) {
  const p = v.backup
  const key = v.key ?? v.name
  // As the server decides: a contributor plans and runs backups, only the owner or an admin restores.
  const canWrite = role !== 'viewer'
  const isOwner = !role
  const [enabled, setEnabled] = useState(p?.enabled ?? false)
  const [schedule, setSchedule] = useState<BackupPolicy['schedule']>(p?.schedule ?? 'daily')
  const [hour, setHour] = useState(p?.hour ?? 3)
  const [keep, setKeep] = useState(p?.keep ?? 7)
  const [restoring, setRestoring] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const dirty = !p ? enabled : p.enabled !== enabled || p.schedule !== schedule || p.hour !== hour || p.keep !== keep

  async function run(action: () => Promise<unknown>) {
    setBusy(true)
    setError('')
    try {
      await action()
      onChange()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="panel volume-card">
      <header className="volume-card-head">
        <span className="header-title">
          <strong className="mono">{v.name}</strong>
          <span className="muted">
            {' '}
            · {v.sizeBytes >= 0 ? formatBytes(v.sizeBytes) : t('taille mesurée bientôt')} · {v.services.join(', ')}
          </span>
        </span>
        {v.postgres && <span className="badge">{t('base postgres : pg_dump')}</span>}
        {v.restored && <span className="badge badge-accent">{t('restauré')}</span>}
      </header>
      <small className="muted mono">{v.docker}</small>

      <div className="setting-row small-setting">
        <span className="header-title">
          <strong>{t('Sauvegardes planifiées')}</strong>
          <span className="muted"> {t('vers le stockage de l’instance')}</span>
        </span>
        <Switch checked={enabled} disabled={busy || !canWrite} onChange={setEnabled} label={t('Sauvegarder {name}', { name: v.name })} />
      </div>
      {!v.postgres && <small className="muted">{t('Copie des fichiers : une base de données qui tourne pendant la sauvegarde peut y être incohérente.')}</small>}
      {enabled && canWrite && (
        <div className="form-row backup-form">
          <label className="field">
            <span>{t('Quand')}</span>
            <select value={schedule} onChange={(e) => setSchedule(e.target.value as BackupPolicy['schedule'])}>
              <option value="daily">{t('Tous les jours')}</option>
              <option value="hourly">{t('Toutes les heures')}</option>
            </select>
          </label>
          {schedule === 'daily' && (
            <label className="field">
              <span>{t('À')}</span>
              <select value={hour} onChange={(e) => setHour(Number(e.target.value))}>
                {Array.from({ length: 24 }, (_, h) => (
                  <option key={h} value={h}>
                    {String(h).padStart(2, '0')}:00
                  </option>
                ))}
              </select>
            </label>
          )}
          <label className="field">
            <span>{t('Garder les')}</span>
            <input type="number" min={1} max={365} value={keep} onChange={(e) => setKeep(Number(e.target.value))} />
          </label>
        </div>
      )}
      {dirty && (
        <div>
          <button
            type="button"
            className="btn btn-primary btn-small"
            disabled={busy}
            onClick={() => run(() => (enabled || p ? api.saveBackupPolicy(of, key, { schedule, hour, keep, enabled }) : Promise.resolve()))}
          >
            {t('Enregistrer')}
          </button>
        </div>
      )}
      {p && (
        <p className="muted backup-status">
          {p.lastStatus === 'running' ? (
            <span className="state-warn">{t('Sauvegarde en cours…')}</span>
          ) : p.lastRunAt ? (
            <>
              {t('Dernière le {date} :', { date: dateTime(p.lastRunAt) })}{' '}
              {p.lastStatus === 'ok' ? <span className="state-up">{t('réussie')}</span> : <span className="state-down">{t('échec')} · {p.lastError}</span>}
            </>
          ) : (
            t('Pas encore de sauvegarde.')
          )}
          {p.enabled && p.nextRunAt && p.lastStatus !== 'running' ? ` ${t('Prochaine le {date}.', { date: dateTime(p.nextRunAt) })}` : ''}
        </p>
      )}
      {error && <p className="error">{error}</p>}
      {p && canWrite && (
        <div className="volume-card-actions">
          <button type="button" className="btn btn-small" disabled={busy || p.lastStatus === 'running'} onClick={() => run(() => api.runBackup(of, key))}>
            {t('Sauvegarder maintenant')}
          </button>
          {isOwner && (
            <button type="button" className="btn btn-small" disabled={busy} onClick={() => setRestoring(true)}>
              {t('Restaurer…')}
            </button>
          )}
        </div>
      )}
      {p && p.restores.length > 0 && (
        <ul className="restore-list">
          {p.restores.map((r) => (
            <li key={r.id}>
              <span>
                <span className="mono">{r.snapshot.slice(0, 8)}</span> → <span className="mono">{r.volume}</span>
                <span className="muted"> · {dateTime(r.createdAt)}</span>
              </span>
              {r.status === 'running' && <span className="state-warn">{t('restauration…')}</span>}
              {r.status === 'error' && <span className="state-down">{t('échec : {error}', { error: r.error ?? '' })}</span>}
              {r.status === 'ok' &&
                (r.inUse ? (
                  <span className="badge badge-accent">{t('utilisé')}</span>
                ) : isOwner && (
                  <button
                    type="button"
                    className="btn btn-small"
                    disabled={busy}
                    onClick={() => {
                      if (
                        window.confirm(
                          v.services.length > 1
                            ? t('Utiliser {restored} à la place de {volume} ? {services} redémarrent sur la sauvegarde ; le volume actuel reste sur le node.', { restored: r.volume, volume: v.name, services: v.services.join(', ') })
                            : t('Utiliser {restored} à la place de {volume} ? {services} redémarre sur la sauvegarde ; le volume actuel reste sur le node.', { restored: r.volume, volume: v.name, services: v.services.join(', ') }),
                        )
                      )
                        run(() => api.useRestore(of, key, r.id))
                    }}
                  >
                    {t('Utiliser ce volume')}
                  </button>
                ))}
            </li>
          ))}
        </ul>
      )}
      {restoring && <RestoreModal of={of} volume={v} onClose={() => setRestoring(false)} onStarted={() => (setRestoring(false), onChange())} />}
    </section>
  )
}

function RestoreModal({ of, volume, onClose, onStarted }: { of: BackupOwner; volume: StackVolume; onClose: () => void; onStarted: () => void }) {
  const [snapshots, setSnapshots] = useState<Snapshot[] | null>(null)
  const [picked, setPicked] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const key = volume.key ?? volume.name
  useEffect(() => {
    api.snapshots(of, key).then(
      (s) => {
        setSnapshots(s)
        setPicked(s[0]?.id ?? '')
      },
      (err) => setError(errorMessage(err)),
    )
  }, [of.kind, of.id, key])
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    try {
      await api.restoreBackup(of, key, picked)
      onStarted()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }
  return (
    <Modal
      title={t('Restaurer {name}', { name: volume.name })}
      subtitle={t('Dans un volume neuf du node : le volume actuel n’est pas touché.')}
      onClose={onClose}
      onSubmit={submit}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose} disabled={busy}>
            {t('Annuler')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={busy || !picked}>
            {busy ? t('Envoi…') : t('Restaurer')}
          </button>
        </>
      }
    >
      {!snapshots && !error && <p className="muted">{t('Lecture des sauvegardes…')}</p>}
      {snapshots && snapshots.length === 0 && <p className="muted">{t('Aucune sauvegarde de ce volume pour le moment.')}</p>}
      {snapshots && snapshots.length > 0 && (
        <div className="snapshot-list" role="radiogroup" aria-label={t('Sauvegarde')}>
          {snapshots.map((s) => (
            <label key={s.id} className={`snapshot ${picked === s.id ? 'on' : ''}`}>
              <input type="radio" name="snapshot" checked={picked === s.id} onChange={() => setPicked(s.id)} />
              <span>{dateTime(s.time)}</span>
              <span className="mono muted">{s.id.slice(0, 8)}</span>
              <span className="muted">{s.sizeBytes ? formatBytes(s.sizeBytes) : ''}</span>
            </label>
          ))}
        </div>
      )}
      {volume.postgres && (
        <p className="muted">
          {t('Base postgres : un postgres de la même image démarre sur le volume neuf et y charge le dump avec pg_restore. Une fois prête, « Utiliser ce volume » fait redémarrer {service} dessus.', { service: volume.postgres })}
        </p>
      )}
      {error && <p className="error">{error}</p>}
    </Modal>
  )
}

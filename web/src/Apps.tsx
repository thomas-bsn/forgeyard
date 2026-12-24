import { lazy, Suspense, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import HostAccessProblems, { RunUserField } from './HostAccess'
import { api, errorMessage, type BindMount, type BindNode, type App, type AppEvent, type AppInput, type AppState, type AppUsage, type Container, type GithubSource, type GpuRequest, type Node, type NodeChoice, type NodeGpus, type Stack } from './api'
import { AppLogo, AreaChart, CopyField, formatBytes, hasRoom, LOGO_COLORS, Modal, OwnerChip, roomLeft, since, Switch, upFor, useRedeploy } from './ui'
import { ImageCropper } from './Cropper'
import { AppVolumes, ProjectDetail, ProjectFormModal, ProjectLogo, projectStates } from './Projects'
import GithubPick from './GithubPick'
import { AppNetworkTab } from './Network'
import Access, { RoleBadge } from './Access'
import Versions from './Versions'
import { formatDateTime, formatNumber, formatTime, lang, t } from './i18n'
// xterm.js is large: it loads only when a terminal opens.
const Terminal = lazy(() => import('./Terminal'))

const POLL_MS = 3000
const USAGE_POLL_MS = 15000

/** What a state is called and how it is coloured, everywhere an app is shown. */
export const stateLabels: Record<AppState, { label: string; tone: 'up' | 'warn' | 'down' | '' }> = {
  // Getters: read in the current language at each use, not frozen at module load.
  pending: { get label() { return t('En attente') }, tone: '' },
  pulling: { get label() { return t('Téléchargement de l’image…') }, tone: 'warn' },
  building: { get label() { return t('Construction de l’image…') }, tone: 'warn' },
  creating: { get label() { return t('Démarrage…') }, tone: 'warn' },
  deploying: { get label() { return t('Mise à jour sans coupure…') }, tone: 'warn' },
  running: { get label() { return t('En ligne') }, tone: 'up' },
  restarting: { get label() { return t('Redémarre en boucle') }, tone: 'down' },
  stopped: { get label() { return t('Arrêtée') }, tone: '' },
  finished: { get label() { return t('Terminée') }, tone: '' },
  exited: { get label() { return t('Plantée') }, tone: 'down' },
  error: { get label() { return t('Erreur') }, tone: 'down' },
  'node-offline': { get label() { return t('Node hors ligne') }, tone: 'down' },
  waiting: { get label() { return t('En attente de ses dépendances') }, tone: 'warn' },
  blocked: { get label() { return t('Bloquée') }, tone: 'down' },
  completed: { get label() { return t('Job terminé') }, tone: 'up' },
  failed: { get label() { return t('Job en échec') }, tone: 'down' },
}

export function appTone(a: App): 'up' | 'warn' | 'down' | '' {
  if (a.crashSuspended && !a.running) return 'down'
  return stateLabels[a.state]?.tone ?? ''
}

export function stateText(a: App): string {
  if (a.crashSuspended && !a.running) return t('Suspendue (crashs)')
  const base = stateLabels[a.state]?.label ?? a.state
  if (a.state === 'exited' || a.state === 'restarting' || a.state === 'failed') {
    if (a.oomKilled) return t('{state} : manque de mémoire', { state: base })
    if (a.exitCode) return t('{state} (code {code})', { state: base, code: a.exitCode })
  }
  if (a.suspended && !a.running) return t('Suspendue')
  return base
}

const containerTones: Record<string, 'up' | 'warn' | 'down' | ''> = {
  running: 'up',
  restarting: 'down',
  paused: 'warn',
  created: '',
  exited: '',
  dead: 'down',
}

const containerLabels = (): Record<string, string> => ({
  running: t('En ligne'),
  restarting: t('Redémarre en boucle'),
  paused: t('En pause'),
  created: t('Créé'),
  exited: t('Arrêté'),
  dead: t('Mort'),
})

export function Dot({ tone }: { tone: string }) {
  return <span className={`dot ${tone ? `dot-${tone}` : ''} ${tone === 'warn' ? 'dot-spin' : ''}`} />
}

function useAppsData(admin: boolean) {
  const [apps, setApps] = useState<App[] | null>(null)
  const [nodes, setNodes] = useState<Node[]>([])
  const [containers, setContainers] = useState<Container[]>([])
  const [projects, setProjects] = useState<Stack[]>([])
  const [error, setError] = useState('')

  async function load() {
    try {
      const [a, n, c, p] = await Promise.all([
        api.apps(),
        admin ? api.nodes() : Promise.resolve([]),
        admin ? api.containers() : Promise.resolve([]),
        api.stacks(),
      ])
      setApps(a)
      setNodes(n)
      setContainers(c)
      setProjects(p)
      setError('')
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  useEffect(() => {
    load()
    const id = setInterval(load, POLL_MS)
    return () => clearInterval(id)
  }, [admin])

  return { apps, nodes, containers, projects, error, load }
}

export default function Apps({
  admin,
  superadmin,
  userId,
  route,
  go,
}: {
  admin: boolean
  superadmin: boolean
  userId: number
  route: string[]
  go: (path: string) => void
}) {
  const { apps, nodes, containers, projects, error, load } = useAppsData(admin)

  // #/projects/3, and #/stacks/3 from older links.
  if ((route[0] === 'projects' || route[0] === 'stacks') && route[1]) {
    if (!apps) return null
    const project = projects.find((p) => p.id === Number(route[1]))
    // A member's own project, or any project for an admin: the full page. Otherwise someone opened a
    // project from a profile: read-only.
    if (project) return <ProjectDetail key={project.id} stack={project} onChange={load} go={go} admin={admin} superadmin={superadmin} />
    return <ProjectPage key={route[1]} id={Number(route[1])} go={go} />
  }

  if (route[0] === 'apps' && route[1]) {
    const app = apps?.find((a) => a.id === Number(route[1]))
    if (!apps) return null
    if (!app) return <NotFound what={t('Cette app n’existe plus.')} go={go} />
    return <AppDetail key={app.id + (route[2] ?? '')} app={app} admin={admin} superadmin={superadmin} userId={userId} nodes={nodes} onChange={load} go={go} openTab={route[2] === 'network' ? 'network' : undefined} />
  }
  if (route[0] === 'containers' && route[2]) {
    const c = containers.find((x) => x.nodeId === Number(route[1]) && x.id === route[2])
    if (!apps) return null
    if (!c) return <NotFound what={t('Ce conteneur n’existe plus, ou son node est hors ligne.')} go={go} />
    return <ContainerDetail container={c} superadmin={superadmin} onChange={load} go={go} />
  }
  return <AppList apps={apps} nodes={nodes} containers={containers} projects={projects} admin={admin} superadmin={superadmin} error={error} onChange={load} go={go} />
}

function NotFound({ what, go }: { what: string; go: (path: string) => void }) {
  return (
    <div className="empty-state">
      <strong>{what}</strong>
      <button type="button" className="btn" onClick={() => go('apps')}>
        {t('← Retour aux apps')}
      </button>
    </div>
  )
}

/**
 * A project opened by someone who does not manage it: reached from a member's profile, shown read-only.
 * The server only sends the apps its owner shows on their profile.
 */
function ProjectPage({ id, go }: { id: number; go: (path: string) => void }) {
  const [stack, setStack] = useState<Stack | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    setStack(null)
    setError('')
    api.stack(id).then(setStack, (err) => setError(errorMessage(err)))
  }, [id])
  if (error) return <NotFound what={t('Ce projet n’existe plus.')} go={go} />
  if (!stack) return null
  return <ProjectDetail stack={stack} onChange={() => {}} go={go} readOnly />
}

type Kind = 'all' | 'apps' | 'external'
type StateFilter = 'all' | 'up' | 'stopped' | 'problem'

/** An external container's exit code, read from Docker's status ("Exited (1) 2 hours ago"). */
function exitCode(c: Container): number {
  const m = /^Exited \((\d+)\)/.exec(c.status)
  return m ? Number(m[1]) : 0
}

function containerTone(c: Container): 'up' | 'warn' | 'down' | '' {
  if (c.state === 'exited' && exitCode(c) !== 0) return 'down'
  return containerTones[c.state] ?? ''
}

function containerText(c: Container): string {
  const code = exitCode(c)
  if (c.state === 'exited' && code !== 0) return t('Planté (code {code})', { code })
  return containerLabels()[c.state] ?? c.state
}

/** One entry of the list: a Forgeyard app or an external container, with what the filters need. */
type Item = { key: string; name: string; tone: string; group: StateFilter; external: boolean; app?: App; container?: Container; project?: Stack }

function toItems(apps: App[], containers: Container[], projects: Stack[]): Item[] {
  const group = (tone: string, running: boolean): StateFilter => (tone === 'down' ? 'problem' : running ? 'up' : 'stopped')
  return [
    // The apps of a project are listed in its card.
    ...projects.map((p) => {
      const tone = projectStates[p.state]?.tone ?? ''
      return { key: `p${p.id}`, name: p.name, tone, group: group(tone, p.state !== 'stopped' && p.state !== 'pending'), external: false, project: p }
    }),
    ...apps
      .filter((a) => !a.stackId)
      .map((a) => {
        const tone = appTone(a)
        return { key: `a${a.id}`, name: a.name, tone, group: group(tone, a.state === 'running' || tone === 'warn'), external: false, app: a }
      }),
    ...containers.map((c) => {
      const tone = containerTone(c)
      return { key: `c${c.nodeId}-${c.id}`, name: c.name, tone, group: group(tone, c.state === 'running'), external: true, container: c }
    }),
  ].sort((x, y) => {
    // Problems first, then what runs, then the rest; Forgeyard's apps before external containers.
    const rank = { problem: 0, up: 1, stopped: 2, all: 3 }
    return rank[x.group] - rank[y.group] || Number(x.external) - Number(y.external) || x.name.localeCompare(y.name)
  })
}

/** The node picked in the Apps tab, remembered across visits; "all" shows every node. */
function useSelectedNode(): [string, (v: string) => void] {
  const [value, setValue] = useState(() => {
    try {
      return localStorage.getItem('appsNode') ?? 'all'
    } catch {
      return 'all'
    }
  })
  return [
    value,
    (v: string) => {
      setValue(v)
      try {
        localStorage.setItem('appsNode', v)
      } catch {
        // Private browsing: the choice just isn't remembered.
      }
    },
  ]
}

function AppList({
  apps,
  nodes,
  containers,
  projects,
  admin,
  superadmin,
  error,
  onChange,
  go,
}: {
  apps: App[] | null
  nodes: Node[]
  containers: Container[]
  projects: Stack[]
  admin: boolean
  superadmin: boolean
  error: string
  onChange: () => void
  go: (path: string) => void
}) {
  const [creating, setCreating] = useState<Source | null>(null)
  const [only, setOnly] = useState<'all' | 'apps' | 'projects'>('all')
  const [query, setQuery] = useState('')
  const [kind, setKind] = useState<Kind>('apps') // Forgeyard's apps first; external containers are one click away
  const [stateFilter, setStateFilter] = useState<StateFilter>('all')
  const [sharedOnly, setSharedOnly] = useState(false)
  const [picked, setPicked] = useSelectedNode()

  const all = toItems(apps ?? [], containers, projects)
  const nodeOf = (i: Item) => i.app?.nodeId ?? i.container?.nodeId ?? i.project?.nodeId
  const choices = nodes.filter((n) => n.state !== 'pending' || all.some((i) => nodeOf(i) === n.id))
  // Users never pick a node: they see their apps, wherever they run.
  const node = admin ? choices.find((n) => String(n.id) === picked) : undefined
  const inNode = all.filter((i) => !node || nodeOf(i) === node.id)

  const q = query.trim().toLowerCase()
  const matchesQuery = (i: Item) =>
    !q ||
    [i.name, i.app?.image ?? i.container?.image ?? '', i.app?.ownerName ?? i.project?.ownerName ?? '', i.container?.composeProject ?? '', ...(i.project?.services.map((a) => a.service ?? '') ?? [])].some((f) =>
      f.toLowerCase().includes(q),
    )
  const byKind = inNode.filter((i) => (kind === 'all' || (kind === 'external') === i.external) && (only === 'all' || i.external || (only === 'projects') === !!i.project))
  const sharedWithMe = (i: Item) => !!(i.app?.role || i.project?.role)
  const shown = byKind.filter((i) => (stateFilter === 'all' || i.group === stateFilter) && (!sharedOnly || sharedWithMe(i)) && matchesQuery(i))

  const newApp = (
    <button type="button" className="btn btn-primary" onClick={() => setCreating('image')}>
      {t('+ Nouvelle app')}
    </button>
  )

  const searchBox = (
    <label className="search">
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
        <circle cx="11" cy="11" r="7" />
        <path d="m20 20-3.5-3.5" />
      </svg>
      <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder={t('Rechercher')} aria-label={t('Rechercher une app')} />
    </label>
  )
  // What the list shows besides Forgeyard's own apps and projects: one menu, only when there is a choice.
  const shownKinds = [
    ['forgeyard', t('Apps et projets'), inNode.filter((i) => !i.external).length],
    ...(inNode.some((i) => i.project) ? ([['apps', t('Apps seules'), inNode.filter((i) => i.app).length], ['projects', t('Projets'), inNode.filter((i) => i.project).length]] as const) : []),
    ...(admin && inNode.some((i) => i.external) ? ([['external', t('Conteneurs externes'), inNode.filter((i) => i.external).length], ['all', t('Tout'), inNode.length]] as const) : []),
  ] as const
  const shownKind = kind === 'external' ? 'external' : kind === 'all' ? 'all' : only === 'apps' ? 'apps' : only === 'projects' ? 'projects' : 'forgeyard'
  const pickKind = (v: string) => {
    setKind(v === 'external' ? 'external' : v === 'all' ? 'all' : 'apps')
    setOnly(v === 'apps' ? 'apps' : v === 'projects' ? 'projects' : 'all')
  }
  const typeFilters =
    shownKinds.length > 1 ? (
      <select className="kind-select" aria-label={t('Afficher')} value={shownKind} onChange={(e) => pickKind(e.target.value)}>
        {shownKinds.map(([value, label, n]) => (
          <option key={value} value={value}>
            {label} ({n})
          </option>
        ))}
      </select>
    ) : null
  const empty =
    apps && shown.length === 0 ? (
      <div className="empty-state">
        {all.length === 0 ? (
          <>
            <strong>{t('Aucune app pour le moment')}</strong>
            <span>{t('Déployez une image Docker, par exemple nginx:alpine sur le port 80.')}</span>
          </>
        ) : (
          <span>{inNode.length === 0 ? t('Aucune app sur ce node.') : t('Rien ne correspond aux filtres.')}</span>
        )}
      </div>
    ) : null

  const createModal =
    creating === 'compose' ? (
      <ProjectFormModal
        admin={admin}
        superadmin={superadmin}
        onSource={setCreating}
        onClose={() => setCreating(null)}
        onSaved={(p) => {
          setCreating(null)
          onChange()
          go(`projects/${p.id}`)
        }}
        onRequest={(id) => {
          setCreating(null)
          go(`support/bind/${id}`)
        }}
      />
    ) : (
      creating && (
        <AppFormModal
          key={creating}
          title={t('Nouvelle app')}
          admin={admin}
          superadmin={superadmin}
          initialSource={creating}
          onCompose={() => setCreating('compose')}
          submitLabel={t('Créer et démarrer')}
          onClose={() => setCreating(null)}
          onSubmit={async (input, logo, bindMounts) => {
            if (bindMounts) {
              const request = await api.createBindRequest({ ...input, bindMounts, logoImage: logo })
              setCreating(null)
              onChange()
              // A superadmin's folders are authorized at once: the app is there. Otherwise the request is followed in the Support.
              go(request.status === 'created' && request.appId ? `apps/${request.appId}` : `support/bind/${request.id}`)
              return
            }
            const app = await api.createApp(input)
            if (logo) await api.setAppLogo(app.id, { mode: 'custom', image: logo }).catch(() => {})
            setCreating(null)
            onChange()
            go(`apps/${app.id}`)
          }}
        />
      )
    )

  // Reference A: one overview, Compose projects with their services, then standalone apps.
  const overviewProjects = shown.filter((i) => i.project)
  const overviewSingles = shown.filter((i) => !i.project)
  const overview = (
    <div className="overview-page">
      <div className="overview-heading"><div><h1>Apps</h1><p>{t('Gère tes apps, projets Compose et conteneurs.')}</p></div>{newApp}</div>
      <div className="overview-filters">
        {searchBox}
        <div className="overview-state-filters" role="group" aria-label={t('Filtrer par état')}>
          {([['all', t('Tout')], ['up', t('En ligne')], ['problem', t('À vérifier')], ['stopped', t('Arrêtées')]] as const).map(([value, label]) => (
            <button key={value} type="button" className={stateFilter === value ? 'selected' : ''} aria-pressed={stateFilter === value} onClick={() => setStateFilter(value)}>{label}<span>{value === 'all' ? byKind.length : byKind.filter((i) => i.group === value).length}</span></button>
          ))}
        </div>
        {all.some(sharedWithMe) && <button type="button" className={`chip ${sharedOnly ? 'on' : ''}`} aria-pressed={sharedOnly} onClick={() => setSharedOnly(!sharedOnly)}>{t('Partagées avec moi')}</button>}
        <span className="spacer" />
        {admin && choices.length > 1 && <select aria-label={t('Filtrer par node')} value={picked} onChange={(e) => setPicked(e.target.value)}><option value="all">{t('Tous les nodes')}</option>{choices.map((n) => <option key={n.id} value={n.id}>{n.name}</option>)}</select>}
        {typeFilters}
      </div>
      {error && <p className="error" role="alert">{error}</p>}
      {empty}
      {overviewProjects.length > 0 && <>
        <div className="overview-section-title"><h2>{t('Projets')} <span>{overviewProjects.length}</span></h2></div>
        <div className="overview-project-list">{overviewProjects.map((item) => <OverviewProject key={item.key} project={item.project!} admin={admin} />)}</div>
      </>}
      {overviewSingles.length > 0 && <>
        <div className="overview-section-title"><h2>{overviewProjects.length ? t('Apps seules') : t('Apps')} <span>{overviewSingles.length}</span></h2></div>
        <div className="overview-app-grid">
          {overviewSingles.map((item) => {
            const nodeName = nodes.find((n) => n.id === nodeOf(item))?.name ?? '—'
            const detail = item.app?.url ? item.app.url.replace(/^https?:\/\//, '') : (item.app?.image ?? item.container?.image ?? '—')
            return <div key={item.key} className={`overview-app-card ${item.tone === 'down' ? 'has-error' : ''}`}>
              <div className="overview-app-top">
                <AppLogo url={item.app?.logo.url ?? item.app?.logo.autoUrl ?? item.container?.logoUrl} color={item.app?.logo.color} name={item.name} size={38} />
                <span className="overview-app-title"><a href={itemHref(item)} className="overview-app-name" title={item.name}>{item.name}</a><small title={detail} className={item.app?.url ? 'overview-url' : ''}>{detail}</small></span>
                {item.app && <CpuSpark ids={item.app.running ? [item.app.id] : []} tone={item.tone} />}
                {item.app && <WithMenu item={item} admin={admin} onChange={onChange} place="table"><span /></WithMenu>}
              </div>
              <div className="overview-app-foot"><span className="overview-app-node" title={nodeName}>{nodeName}{item.app?.state === 'running' && item.app.cpuPercent !== undefined ? ` · ${t('{n} % CPU', { n: Math.round(item.app.cpuPercent) })}` : ''}</span><RoleBadge role={item.app?.role} via={item.app?.via} /><span className={`overview-status ${item.tone}`}>{itemState(item)}</span></div>
            </div>
          })}
        </div>
      </>}
    </div>
  )
  return <>{overview}{createModal}</>
}

/** The CPU of the last hour of some apps, summed, as a small line; nothing until measures exist. */
function CpuSpark({ ids, tone }: { ids: number[]; tone: string }) {
  const [points, setPoints] = useState<number[]>([])
  const key = ids.join(',')
  useEffect(() => {
    let live = true
    if (!ids.length) return
    Promise.all(ids.map((id) => api.appUsage(id).then((u) => u.samples.map((x) => x.cpu), () => [] as number[]))).then((all) => {
      if (!live) return
      const len = Math.max(0, ...all.map((a) => a.length))
      const sum = Array.from({ length: len }, (_, i) => all.reduce((total, a) => total + (a[a.length - len + i] ?? 0), 0))
      const step = Math.max(1, Math.ceil(sum.length / 24))
      setPoints(sum.filter((_, i) => i % step === 0))
    })
    return () => { live = false }
  }, [key])
  if (points.length < 2) return <span className="overview-spark" aria-hidden="true" />
  const w = 84, h = 24, max = Math.max(...points, 1)
  const d = points.map((y, i) => `${i ? 'L' : 'M'}${((i / (points.length - 1)) * w).toFixed(1)} ${(h - 2 - (y / max) * (h - 4)).toFixed(1)}`).join(' ')
  return <svg className={`overview-spark ${tone}`} viewBox={`0 0 ${w} ${h}`} aria-hidden="true"><path d={d} /></svg>
}

function OverviewProject({ project, admin }: { project: Stack; admin: boolean }) {
  const state = projectStates[project.state] ?? { label: project.state, tone: '' }
  return <a href={`#/projects/${project.id}`} className={`overview-project ${state.tone === 'down' ? 'has-error' : ''}`}>
    <div className="overview-project-head"><ProjectLogo project={project} size={38} /><span className="overview-project-title"><strong>{project.name}</strong><small className="overview-url">{project.url?.replace(/^https?:\/\//, '') ?? t('{n} services', { n: project.services.length })}</small></span><CpuSpark ids={project.services.filter((x) => x.running).map((x) => x.id)} tone={state.tone} /></div>
    <div className="overview-services">{project.services.slice(0, 8).map((service) => <span className="overview-service" key={service.id} title={`${service.image} · ${service.memoryMb} ${t('Mo')}`}><span className={`overview-dot ${appTone(service)}`} />{service.service}</span>)}{project.services.length > 8 && <span className="muted">+{project.services.length - 8}</span>}</div>
    <div className="overview-app-foot"><span className="overview-app-node">{project.nodeName}{admin && project.ownerName ? ` · ${project.ownerName}` : ''}</span><RoleBadge role={project.role} /><span className={`overview-status ${state.tone}`}>{state.label}</span></div>
  </a>
}

function itemHref(i: Item): string {
  if (i.project) return `#/projects/${i.project.id}`
  return i.app ? `#/apps/${i.app.id}` : `#/containers/${i.container!.nodeId}/${i.container!.id}`
}

function itemState(i: Item): string {
  if (i.project) return projectStates[i.project.state]?.label ?? i.project.state
  return i.app ? stateText(i.app) : containerText(i.container!)
}

/** The confirmation of an app's deletion, which takes its data with it. */
function deleteQuestion(app: App): string {
  const data = app.volumes.length ? t(' et ses données ({paths})', { paths: app.volumes.map((v) => v.path).join(', ') }) : ''
  return t('Supprimer l’app « {name} » ? Son conteneur, son enregistrement DNS{data} seront supprimés.', { name: app.name, data })
}

/** An app of the list with a "⋯" menu of its actions; external containers have none. */
function WithMenu({ item, admin, onChange, place, children }: { item: Item; admin: boolean; onChange: () => void; place: 'table'; children: ReactNode }) {
  const app = item.app
  const [open, setOpen] = useState(false)
  const [moving, setMoving] = useState(false)
  const [removing, setRemoving] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const close = (e: MouseEvent | KeyboardEvent) => {
      if (e instanceof KeyboardEvent ? e.key === 'Escape' : !ref.current?.contains(e.target as globalThis.Node)) setOpen(false)
    }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', close)
    return () => {
      document.removeEventListener('mousedown', close)
      document.removeEventListener('keydown', close)
    }
  }, [open])
  if (!app) return <>{children}</>
  // A viewer only reads: no menu at all. A contributor runs the app but does not delete it.
  if (app.role === 'viewer') return <>{children}</>

  const act = (action: () => Promise<unknown>, removes = false) => async () => {
    setOpen(false)
    if (removes) setRemoving(true)
    try {
      await action()
      onChange()
    } catch (err) {
      setRemoving(false)
      window.alert(errorMessage(err))
    }
  }
  return (
    <div className={`menu-wrap menu-${place}${removing ? ' node-removing app-removing' : ''}`} ref={ref}>
      {children}
      <button type="button" className={`item-menu-btn ${open ? 'open' : ''}`} aria-label={t('Actions de {name}', { name: app.name })} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)}>
        <svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
          <circle cx="5" cy="12" r="2" />
          <circle cx="12" cy="12" r="2" />
          <circle cx="19" cy="12" r="2" />
        </svg>
      </button>
      {open && (
        <div className="item-menu" role="menu">
          {app.url && (
            <a role="menuitem" href={app.url} target="_blank" rel="noopener noreferrer" onClick={() => setOpen(false)}>
              {t('Ouvrir le site')}
            </a>
          )}
          {app.running ? (
            <button type="button" role="menuitem" onClick={act(() => api.appAction(app.id, 'stop'))}>
              {t('Arrêter')}
            </button>
          ) : (
            <button type="button" role="menuitem" disabled={app.suspended || (!!app.bindMounts?.length && !app.bindAuthorized)} onClick={act(() => api.appAction(app.id, 'start'))}>
              {t('Démarrer')}
            </button>
          )}
          <button type="button" role="menuitem" disabled={app.suspended || (!!app.bindMounts?.length && !app.bindAuthorized)} onClick={act(() => api.appAction(app.id, 'redeploy'))}>
            {t('Redéployer')}
          </button>
          {app.stackId ? (
            <a role="menuitem" href={`#/projects/${app.stackId}`} onClick={() => setOpen(false)}>
              {t('Voir son projet')}
            </a>
          ) : null}
          {admin && !app.stackId && (
            <button
              type="button"
              role="menuitem"
              disabled={!!app.movingFrom}
              onClick={() => {
                setOpen(false)
                setMoving(true)
              }}
            >
              {t('Changer de node…')}
            </button>
          )}
          {!app.stackId && !app.role && (
            <button
              type="button"
              role="menuitem"
              className="danger"
              onClick={() => {
                if (window.confirm(deleteQuestion(app))) act(() => api.deleteApp(app.id), true)()
                else setOpen(false)
              }}
            >
              {t('Supprimer')}
            </button>
          )}
        </div>
      )}
      {moving && (
        <MoveApp
          app={app}
          onClose={() => setMoving(false)}
          onMoved={() => {
            setMoving(false)
            onChange()
          }}
        />
      )}
    </div>
  )
}

/** The Docker Hub logo of an image, as the server serves it (see hubRepo on the server). */
function hubLogoURL(image: string): string | undefined {
  let ref = image.trim().toLowerCase().split('@')[0]
  const colon = ref.lastIndexOf(':')
  if (colon > ref.lastIndexOf('/')) ref = ref.slice(0, colon)
  let parts = ref.split('/').filter(Boolean)
  if (parts.length > 1 && (/[.:]/.test(parts[0]) || parts[0] === 'localhost')) {
    if (!['docker.io', 'index.docker.io', 'registry-1.docker.io'].includes(parts[0])) return undefined
    parts = parts.slice(1)
  }
  if (parts.length === 1) parts = ['library', parts[0]]
  return parts.length === 2 ? `/api/logos?repo=${encodeURIComponent(parts.join('/'))}` : undefined
}

function nodeChoiceLabel(c: NodeChoice): string {
  return `${c.name} · ${t('{size} libres', { size: formatBytes(c.freeMemoryBytes) })} · ${c.cpus} CPU · ${c.apps > 1 ? t('{n} apps', { n: c.apps }) : t('{n} app', { n: c.apps })}${roomLeft(c)}${c.recommended ? ` ${t('(recommandée)')}` : ''}`
}

// compose: a docker-compose.yml, deployed as a project (its form is in Projects.tsx).
export type Source = 'image' | 'dockerfile' | 'compose' | 'sandbox' | 'github'

// The systems a sandbox starts from in one click; any other image works too.
const sandboxSystems = [
  { image: 'debian:bookworm', label: 'Debian 12' },
  { image: 'ubuntu:24.04', label: 'Ubuntu 24.04' },
  { image: 'alpine:3.21', label: 'Alpine 3.21' },
]

const sourceIcons: Record<string, ReactNode> = {
  // A whale carrying containers.
  image: (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" aria-hidden="true">
      <path d="M2.5 12.5h16.8c.9-1.6 2.2-2.2 3.2-2.1-.2 1.2-.9 2-1.9 2.3-1.3 4.3-5 6.8-10 6.8-4.6 0-7.4-2.8-8.1-7Z" />
      <path d="M5 9.5h3v3H5zM8 9.5h3v3H8zM11 9.5h3v3h-3zM8 6.5h3v3H8zM11 6.5h3v3h-3z" strokeWidth="1.4" />
    </svg>
  ),
  dockerfile: (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8Z" />
      <path d="M14 3v5h5M9 13h6M9 17h4" />
    </svg>
  ),
  // Four containers.
  compose: (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" aria-hidden="true">
      <rect x="3" y="3" width="8" height="8" rx="2" />
      <rect x="13" y="3" width="8" height="8" rx="2" />
      <rect x="3" y="13" width="8" height="8" rx="2" />
      <rect x="13" y="13" width="8" height="8" rx="2" />
    </svg>
  ),
  sandbox: (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="3" y="4" width="18" height="16" rx="2" />
      <path d="m7 9 3 3-3 3M13 15h4" />
    </svg>
  ),
  github: (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
      <path d="M12 .3a12 12 0 0 0-3.8 23.4c.6.1.8-.3.8-.6v-2c-3.3.7-4-1.6-4-1.6-.6-1.4-1.4-1.8-1.4-1.8-1-.7.1-.7.1-.7 1.2.1 1.8 1.2 1.8 1.2 1.1 1.8 2.8 1.3 3.5 1 .1-.8.4-1.3.8-1.6-2.7-.3-5.5-1.3-5.5-5.9 0-1.3.5-2.4 1.2-3.2-.1-.3-.5-1.5.1-3.2 0 0 1-.3 3.3 1.2a11.5 11.5 0 0 1 6 0C17.3 4.7 18.3 5 18.3 5c.6 1.7.2 2.9.1 3.2.8.8 1.2 1.9 1.2 3.2 0 4.6-2.8 5.6-5.5 5.9.4.4.8 1.1.8 2.2v3.3c0 .3.2.7.8.6A12 12 0 0 0 12 .3" />
    </svg>
  ),
}

const sources: { key: Source; label: string }[] = [
  { key: 'image', label: 'Image' },
  { key: 'dockerfile', label: 'Dockerfile' },
  { key: 'compose', label: 'Docker Compose' },
  { key: 'sandbox', label: 'Sandbox' },
  { key: 'github', label: 'GitHub' },
]

/** Where a new app comes from. disabled: the sources that cannot be picked (an app's kind is set at creation). */
export function SourcePick({ source, onPick, disabled }: { source: Source; onPick: (s: Source) => void; disabled?: (s: Source) => boolean }) {
  return (
    <div className="source-pick" role="radiogroup" aria-label={t('D’où vient l’app')}>
      {sources.map((s) => (
        <button
          key={s.key}
          type="button"
          role="radio"
          aria-checked={source === s.key}
          className={`source-chip ${source === s.key ? 'on' : ''}`}
          disabled={disabled?.(s.key)}
          onClick={() => onPick(s.key)}
        >
          {sourceIcons[s.key]}
          {s.label}
        </button>
      ))}
    </div>
  )
}

const dockerfileExample = () => `FROM nginx:alpine
RUN echo '${t('Bonjour !')}' > /usr/share/nginx/html/index.html`

/** The image a Dockerfile starts from, its first FROM: its logo is the app's. */
function dockerfileBase(dockerfile: string): string {
  for (const line of dockerfile.split('\n')) {
    let f = line.trim().split(/\s+/)
    if (f.length < 2 || f[0].toUpperCase() !== 'FROM') continue
    f = f.slice(1)
    while (f.length > 1 && f[0].startsWith('--')) f = f.slice(1)
    return f[0]
  }
  return ''
}

/** The ports a Dockerfile exposes, from its EXPOSE lines (TCP only). */
/** The paths a Dockerfile keeps: its VOLUME lines, as a JSON array or separated by spaces. */
function dockerfileVolumes(dockerfile: string): string[] {
  const out: string[] = []
  for (const line of dockerfile.split('\n')) {
    const m = line.trim().match(/^VOLUME\s+(.+)$/i)
    if (!m) continue
    let paths: string[]
    try {
      paths = m[1].trim().startsWith('[') ? JSON.parse(m[1]) : m[1].trim().split(/\s+/)
    } catch {
      continue
    }
    for (const p of paths) if (typeof p === 'string' && p.startsWith('/') && !out.includes(p)) out.push(p)
  }
  return out
}

function dockerfileExposed(dockerfile: string): number[] {
  const ports: number[] = []
  for (const line of dockerfile.split('\n')) {
    const f = line.trim().split(/\s+/)
    if (f[0]?.toUpperCase() !== 'EXPOSE') continue
    for (const p of f.slice(1)) {
      const [num, proto] = p.split('/')
      const n = Number(num)
      if (Number.isInteger(n) && n > 0 && n < 65536 && (!proto || proto === 'tcp') && !ports.includes(n)) ports.push(n)
    }
  }
  return ports
}

function AppFormModal({
  title,
  submitLabel,
  initial,
  admin,
  superadmin,
  initialSource,
  canReveal,
  onCompose,
  onSubmit,
  onClose,
}: {
  title: string
  submitLabel: string
  initial?: App
  // canReveal: the signed-in user may read the saved values, which are never sent with the app.
  canReveal?: boolean
  initialSource?: Source
  // onCompose: Docker Compose picked, whose form takes the place of this one.
  onCompose?: () => void
  // Admins pick the node of a new app; users' apps go to the recommended one.
  admin?: boolean
  // A superadmin's folders are authorized at once, the others' wait for a decision.
  superadmin?: boolean
  // logo: a framed picture chosen at creation, as a data URL.
  onSubmit: (input: AppInput, logo?: string, bindMounts?: BindMount[]) => Promise<void>
  onClose: () => void
}) {
  const [source, setSource] = useState<Source>(initialSource ?? (initial?.kind === 'sandbox' ? 'sandbox' : initial?.github ? 'github' : initial?.dockerfile ? 'dockerfile' : 'image'))
  const [name, setName] = useState(initial?.name ?? '')
  const [image, setImage] = useState(initial?.dockerfile || initial?.github ? '' : (initial?.image ?? ''))
  const [dockerfile, setDockerfile] = useState(initial?.dockerfile ?? '')
  const [github, setGithub] = useState<GithubSource>(initial?.github ?? { installationId: 0, repoId: 0, branch: '', context: '', dockerfile: '' })
  const [logo, setLogo] = useState('')
  const [choices, setChoices] = useState<NodeChoice[]>([])
  const [nodeId, setNodeId] = useState(0)
  const [useBinds, setUseBinds] = useState(false)
  const [bindMounts, setBindMounts] = useState<BindMount[]>([{ source: '', target: '', readOnly: true }])
  const [bindNodes, setBindNodes] = useState<BindNode[]>([])
  const [bindNodeError, setBindNodeError] = useState('')
  useEffect(() => {
    if (!useBinds) return
    let live = true
    api.bindNodes().then((nodes) => {
      if (!live) return
      setBindNodes(nodes)
      setBindNodeError('')
      setNodeId((id) => nodes.some((n) => n.id === id) ? id : (nodes[0]?.id ?? 0))
    }, (err) => live && setBindNodeError(errorMessage(err)))
    return () => { live = false }
  }, [useBinds])

  const [domain, setDomain] = useState('')
  useEffect(() => {
    if (initial) return
    api.instance().then((i) => setDomain(i.appsDomain ?? ''), () => {})
    if (!admin) return
    api.nodeChoices().then((c) => {
      setChoices(c)
      setNodeId((c.find((x) => hasRoom(x, 512, 0)) ?? c[0])?.id ?? 0)
    }, () => {})
  }, [admin, initial])
  // The logo preview follows the image once typing pauses, not at every key (each name is looked up).
  const logoImage = source === 'dockerfile' ? dockerfileBase(dockerfile) : source === 'github' ? '' : image
  const sandbox = source === 'sandbox'
  const [settledImage, setSettledImage] = useState(logoImage)
  useEffect(() => {
    const timer = setTimeout(() => setSettledImage(logoImage), 600)
    return () => clearTimeout(timer)
  }, [logoImage])
  const [cropping, setCropping] = useState<File | null>(null)
  const logoFile = useRef<HTMLInputElement>(null)
  const [port, setPort] = useState(String(initial?.port ?? 80))
  // The port fills in from what the image (or the Dockerfile) declares, until it is typed by hand.
  const [portTouched, setPortTouched] = useState(!!initial)
  const [declared, setDeclared] = useState<{ image: string; ports: number[]; volumes: string[]; volumesFrom?: string; hub?: string; error?: string } | null>(null)
  useEffect(() => {
    if (!settledImage.trim() || sandbox) return
    let live = true
    api.imagePorts(settledImage).then(
      (r) => live && setDeclared({ image: settledImage, ports: r.ports, volumes: r.volumes ?? [], volumesFrom: r.volumesFrom, hub: r.hub, error: r.error }),
      (err) => live && setDeclared({ image: settledImage, ports: [], volumes: [], error: errorMessage(err) }),
    )
    return () => {
      live = false
    }
  }, [settledImage, sandbox])
  const exposed = source === 'dockerfile' ? dockerfileExposed(dockerfile) : []
  const fromImage = declared?.image === settledImage ? declared.ports : null
  const suggested = exposed.length ? exposed : (fromImage ?? [])
  const suggestedKey = suggested.join(',')
  useEffect(() => {
    if (!portTouched && suggestedKey) setPort(suggestedKey.split(',')[0])
  }, [suggestedKey, portTouched])
  const [memory, setMemory] = useState(String(initial?.memoryMb ?? 512))
  const [cpu, setCpu] = useState(initial?.cpuReservation ? String(initial.cpuReservation) : '')
  // The saved variables come back as names only: a row keeps its value until a new one is typed.
  const [env, setEnv] = useState<{ key: string; value: string; kept?: boolean }[]>((initial?.envKeys ?? []).map((key) => ({ key, value: '', kept: true })))
  // Volumes start with the paths the image keeps (its VOLUMEs), until they are edited by hand.
  const [volumes, setVolumes] = useState<string[]>((initial?.volumes ?? []).filter((v) => !v.builtin).map((v) => v.path))
  const [volumesTouched, setVolumesTouched] = useState(!!initial)
  const [volumesOpen, setVolumesOpen] = useState(volumes.length > 0)
  // Suggested: the Dockerfile's VOLUMEs, then those of the image (declared by it, or known for it).
  const imageVolumes = declared?.image === settledImage ? declared.volumes : []
  const fileVolumes = source === 'dockerfile' ? dockerfileVolumes(dockerfile) : []
  const declaredVolumes = [...fileVolumes, ...imageVolumes.filter((v) => !fileVolumes.includes(v))]
  const knownOnly = fileVolumes.length === 0 && declared?.image === settledImage && declared.volumesFrom === 'known'
  const imageName = settledImage.split('/').pop()?.split(':')[0] ?? ''
  const docs = declared?.image === settledImage ? declared.hub : undefined
  const declaredKey = declaredVolumes.join('\n')
  // Until edited by hand, the volumes follow the suggestions: another image drops the previous one's.
  useEffect(() => {
    if (volumesTouched) return
    setVolumes(declaredKey ? declaredKey.split('\n') : [])
    if (declaredKey) setVolumesOpen(true)
  }, [declaredKey, volumesTouched])
  const editVolumes = (v: string[]) => {
    setVolumes(v)
    setVolumesTouched(true)
  }
  const keptCount = volumes.filter((v) => v.trim()).length
  const [gpu, setGpu] = useState<GpuRequest | undefined>(initial?.gpu)
  const [runUser, setRunUser] = useState(initial?.user ?? '')
  const [envOpen, setEnvOpen] = useState(env.length > 0)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      const vars: Record<string, string> = {}
      const keep: string[] = []
      for (const { key, value, kept } of env) {
        if (!key.trim()) continue
        if (kept) keep.push(key.trim())
        else vars[key.trim()] = value
      }
      await onSubmit(
        {
          name: initial ? undefined : name,
          kind: initial ? undefined : sandbox ? 'sandbox' : 'web',
          image: source === 'dockerfile' || source === 'github' ? '' : image,
          dockerfile: source === 'dockerfile' ? dockerfile : '',
          github: source === 'github' ? github : undefined,
          port: Number(port),
          memoryMb: Number(memory),
          cpuReservation: Number(cpu) || undefined,
          env: vars,
          keepEnv: keep.length ? keep : undefined,
          volumes: volumes.map((v) => v.trim()).filter(Boolean),
          nodeId: nodeId || undefined,
          gpu,
          user: runUser.trim() || undefined,
        },
        logo || undefined,
        useBinds ? bindMounts : undefined,
      )
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  const shownName = initial?.name ?? (name || t('mon-app'))
  const address = sandbox
    ? (initial?.ssh ?? `ssh ${shownName}@… -p 2222`)
    : (initial?.url?.replace(/^https?:\/\//, '') ?? (domain ? `${shownName}.${domain}` : ''))
  const node = initial ? initial.nodeName : choices.find((c) => c.id === nodeId)
  const bindNode = useBinds ? bindNodes.find((n) => n.id === nodeId) : undefined
  const setCount = env.filter((v) => v.key.trim()).length

  const chosen = typeof node === 'object' ? node : undefined
  const previewNode = useBinds ? bindNode : chosen
  // The memory limit is reserved on the node, but an app only uses what it needs: a limit that fits in the
  // reservations and is above the free memory only warns. Without a measure yet, the row is left out rather than shown as full.
  const free = chosen?.freeMemoryBytes || undefined
  const full = !useBinds && !!chosen && !hasRoom(chosen, Number(memory), Number(cpu))
  const overFree = !full && free !== undefined && Number(memory) * 1024 * 1024 > free
  const aside = (
    <>
      <span className="aside-label">{t('Aperçu')}</span>
      <div className="app-preview">
        <span className="app-preview-logo">
          {initial ? (
            <AppLogo url={initial.logo.url} color={initial.logo.color} name={initial.name} size={72} />
          ) : logo ? (
            <img className="app-logo" src={logo} alt="" style={{ width: 72, height: 72 }} />
          ) : (
            <AppLogo url={hubLogoURL(settledImage)} name={shownName} size={72} />
          )}
        </span>
        <strong className="app-preview-name">{shownName}</strong>
        {address ? <span className="app-preview-url">{address}</span> : <span className="muted app-preview-meta">{t('pas encore d’adresse web')}</span>}
        {!initial && (
          <span className="app-preview-meta muted">
            {logo ? t('Ton logo') : t('Logo de l’image')} ·{' '}
            <button type="button" className="link-button" onClick={() => logoFile.current?.click()}>
              {t('changer')}
            </button>
            {logo && (
              <>
                {' · '}
                <button type="button" className="link-button" onClick={() => setLogo('')}>
                  {t('automatique')}
                </button>
              </>
            )}
          </span>
        )}
      </div>
      {!useBinds && choices.length > 1 && (
        <label className="field">
          <span>Node</span>
          <select value={nodeId} onChange={(e) => setNodeId(Number(e.target.value))}>
            {choices.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
                {roomLeft(c)}
                {c.recommended ? ` ${t('(recommandé)')}` : ''}
              </option>
            ))}
          </select>
        </label>
      )}
      <dl className="aside-facts">
        {(useBinds || choices.length <= 1) && (
          <>
            <dt>Node</dt>
            <dd>{useBinds ? (bindNode?.name ?? t('à choisir')) : typeof node === 'string' ? node : chosen ? chosen.name : t('le plus puissant (auto)')}</dd>
          </>
        )}
        {previewNode && (
          <>
            <dt>Machine</dt>
            <dd>
              {previewNode.cpus} CPU · {previewNode.apps > 1 ? t('{n} apps', { n: previewNode.apps }) : t('{n} app', { n: previewNode.apps })}
            </dd>
            {!useBinds && free !== undefined && (
              <>
                <dt>{t('Mémoire libre')}</dt>
                <dd className={overFree ? 'state-warn' : ''}>{formatBytes(free)}</dd>
              </>
            )}
            {!useBinds && !!chosen?.memoryAllocatableBytes && (
              <>
                <dt>{t('RAM réservée')}</dt>
                <dd className={full ? 'state-warn' : ''}>{formatBytes(chosen.memoryReservedBytes)} / {formatBytes(chosen.memoryAllocatableBytes)}</dd>
                <dt>{t('CPU réservé')}</dt>
                <dd className={full ? 'state-warn' : ''}>{formatNumber(chosen.cpuReserved)} / {formatNumber(chosen.cpuAllocatable)}</dd>
              </>
            )}
          </>
        )}
        <dt>{t('Données')}</dt>
        <dd>{useBinds ? `${t('{n} accès hôte', { n: bindMounts.length })}${keptCount ? ` · ${t('{n} volume(s)', { n: keptCount })}` : ''}` : sandbox ? t('/root gardé') : keptCount ? (keptCount > 1 ? t('{n} volumes', { n: keptCount }) : t('{n} volume', { n: keptCount })) : t('non gardées')}</dd>
        {useBinds && <><dt>{t('Autorisation')}</dt><dd>{superadmin ? t('Automatique (superadmin)') : t('À approuver par un superadmin')}</dd></>}
        <dt>{t('Source')}</dt>
        <dd>{sandbox ? t('Linux, accès SSH') : source === 'dockerfile' || source === 'github' ? t('construite') : t('téléchargée')}</dd>
      </dl>
      {full && (
        <p className="aside-note aside-warn">
          {t('Ce node n’a plus assez de place à réserver pour cette app : baissez sa mémoire ou son CPU, choisissez un autre node, ou augmentez le sur-engagement dans Réglages › Capacité.')}
        </p>
      )}
      {overFree && (
        <p className="aside-note aside-warn">
          {t('La limite ({memory} Mo) dépasse la mémoire libre du node : l’app démarre quand même, elle n’en prend que ce qu’elle utilise. Si elle monte jusque-là, elle risque d’être arrêtée faute de mémoire.', { memory })}
        </p>
      )}
      {initial && <p className="muted aside-note">{t('Enregistrer redéploie l’app sans coupure.')}</p>}
      <span className="aside-spacer" />
      {error && <p className="error">{error}</p>}
      <button type="submit" className="btn btn-primary btn-block btn-big" disabled={busy}>
        {busy ? t('Envoi…') : useBinds && !superadmin ? t('Envoyer la demande') : submitLabel}
      </button>
      <button type="button" className="link-button aside-cancel" onClick={onClose} disabled={busy}>
        {t('Annuler')}
      </button>
    </>
  )

  return (
    <Modal title={title} onClose={onClose} onSubmit={submit} aside={aside}>
      <SourcePick
        source={source}
        // A sandbox stays one, an app stays one: the kind is set at creation. A project starts from Nouvelle app only.
        disabled={(k) => busy || (k === 'compose' && !onCompose) || (!!initial && (k === 'sandbox') !== (initial.kind === 'sandbox'))}
        onPick={(k) => {
          if (k === 'compose') return onCompose?.()
          setSource(k)
          if (k !== 'image') { setUseBinds(false); if (!admin) setNodeId(0) }
          if (k === 'sandbox' && !image.trim()) setImage(sandboxSystems[0].image)
        }}
      />
      {sandbox ? (
        <div className="field">
          <span>{t('Système')}</span>
          <div className="os-pick">
            {sandboxSystems.map((o) => (
              <button key={o.image} type="button" className={`os-chip ${image === o.image ? 'on' : ''}`} onClick={() => setImage(o.image)}>
                <AppLogo url={hubLogoURL(o.image)} name={o.label} size={22} />
                {o.label}
              </button>
            ))}
          </div>
          <input className="mono" aria-label="Image" value={image} onChange={(e) => setImage(e.target.value)} placeholder="debian:bookworm" required />
          <small>
            {t('Une machine Linux qui tourne en continu, sans adresse web : on s’y connecte en SSH avec une clé de Mon profil › Clés SSH. Son /root est gardé entre les redéploiements.')}
          </small>
        </div>
      ) : source === 'image' ? (
        <label className="field">
          <span>Image</span>
          <input className="mono" value={image} onChange={(e) => setImage(e.target.value)} placeholder="nginx:alpine" required autoFocus={!!initial} />
          <small>{t('Une image publiée : Docker Hub, ghcr.io…')}</small>
        </label>
      ) : source === 'github' ? (
        <GithubPick value={github} onChange={setGithub} />
      ) : (
        <label className="field">
          <span>Dockerfile</span>
          <textarea className="mono" rows={8} value={dockerfile} onChange={(e) => setDockerfile(e.target.value)} placeholder={dockerfileExample()} spellCheck={false} required />
          <small>{t('Construit sur le node, sans autres fichiers : COPY ne trouve rien, récupère ton code avec RUN git clone ou ADD d’une URL.')}</small>
        </label>
      )}
      <div className="form-row form-row-app">
        {!initial && (
          <label className="field">
            <span>{t('Nom')}</span>
            <input value={name} onChange={(e) => setName(e.target.value)} placeholder={t('mon-app')} pattern="[a-z0-9]([a-z0-9\-]{0,30}[a-z0-9])?" title={t('a-z, 0-9 et -, sans tiret au début ni à la fin')} required autoFocus />
          </label>
        )}
        {!sandbox && (
          <label className="field">
            <span>Port</span>
            <input
              type="number"
              min={1}
              max={65535}
              value={port}
              onChange={(e) => {
                setPort(e.target.value)
                setPortTouched(true)
              }}
              required
              title={t('Le port sur lequel l’app écoute dans son conteneur')}
            />
            {suggested.length > 0 && suggested.includes(Number(port)) ? (
              <small>{exposed.length ? t('Du Dockerfile ✓') : t('Lu dans l’image ✓')}</small>
            ) : suggested.length > 0 ? (
              <small>
                {exposed.length ? t('Le Dockerfile indique') : t('L’image indique')}{' '}
                {suggested.map((p) => (
                  <button key={p} type="button" className="link-button" onClick={() => setPort(String(p))}>
                    {p}
                  </button>
                ))}
              </small>
            ) : (
              fromImage && <small>{declared?.error ? t('Port introuvable : {error}.', { error: declared.error }) : t('L’image n’indique pas de port : voir sa doc.')}</small>
            )}
          </label>
        )}
        <label className="field">
          <span>{t('Mémoire (Mo)')}</span>
          <input type="number" min={64} max={16384} step={64} value={memory} onChange={(e) => setMemory(e.target.value)} required />
        </label>
        <label className="field">
          <span>{t('CPU réservé (cœurs)')}</span>
          <input type="number" min={0} max={256} step="any" value={cpu} onChange={(e) => setCpu(e.target.value)} placeholder={t('aucun')} title={t('Gardé pour l’app sur son node, facultatif : elle passe avant les autres quand le CPU manque, sans être limitée.')} />
        </label>
      </div>
      {!initial && source !== 'compose' && source !== 'github' && (
        <div className="field">
          <div className="setting-row">
            <Switch checked={useBinds} onChange={(value) => { setUseBinds(value); if (!value && !admin) setNodeId(0) }} label={t('Monter un dossier du node')} />
            <strong>{t('Monter un dossier du node')}</strong>
          </div>
          <small>{t('Donne à l’app l’accès à un dossier qui existe déjà sur le node (bind mount). Les volumes ci-dessous restent gérés par Forgeyard.')}</small>
          {useBinds && <>
            <small>{superadmin ? t('Tu es superadmin : ces dossiers sont autorisés automatiquement, sans demande.') : t('Monter un dossier du node demande l’accord d’un superadmin. L’app est créée quand il approuve, et tu suis la demande dans Support.')}</small>
            <label className="field"><span>{t('Node qui héberge ces dossiers')}</span>
              <select value={nodeId || ''} onChange={(e) => setNodeId(Number(e.target.value))} required>
                <option value="" disabled>{t('Choisir un node')}</option>
                {bindNodes.map((n) => <option key={n.id} value={n.id}>{n.name} · {n.online ? t('en ligne') : t('hors ligne')}</option>)}
              </select>
            </label>
            {bindNodeError && <p className="error">{bindNodeError}</p>}
            {!bindNodeError && bindNodes.length === 0 && <p className="muted">{t('Aucun node disponible pour une demande.')}</p>}
            {bindMounts.map((m, i) => <div className="panel" key={i}>
              <label className="field"><span>{t('Source sur l’hôte')}</span><input className="mono" placeholder="/srv/media" value={m.source} onChange={(e) => setBindMounts(bindMounts.map((x,j) => j === i ? {...x, source:e.target.value} : x))} required /></label>
              <label className="field"><span>{t('Destination dans le conteneur')}</span><input className="mono" placeholder="/media" value={m.target} onChange={(e) => setBindMounts(bindMounts.map((x,j) => j === i ? {...x, target:e.target.value} : x))} required /></label>
              <label className="field"><span>{t('Accès')}</span><select value={m.readOnly ? 'ro' : 'rw'} onChange={(e) => setBindMounts(bindMounts.map((x,j) => j === i ? {...x, readOnly:e.target.value === 'ro'} : x))}><option value="ro">{t('Lecture seule')}</option><option value="rw">{t('Lecture / écriture')}</option></select></label>
              <button type="button" className="link-button" disabled={bindMounts.length === 1} onClick={() => setBindMounts(bindMounts.filter((_,j) => j !== i))}>{t('Retirer ce montage')}</button>
            </div>)}
            <button type="button" className="btn btn-small" disabled={bindMounts.length >= 10} onClick={() => setBindMounts([...bindMounts,{source:'',target:'',readOnly:true}])}>{t('+ Ajouter un montage')}</button>
          </>}
        </div>
      )}
      <details className="field" open={envOpen} onToggle={(e) => setEnvOpen(e.currentTarget.open)}>
        <summary>
          {t('Variables d’environnement')} <span className="muted">{setCount ? `· ${setCount}` : `· ${t('aucune')}`}</span>
        </summary>
        <div className="env-list">
          {env.map((v, i) => (
            <div className="env-row" key={i}>
              <input aria-label={t('Nom de la variable')} value={v.key} readOnly={v.kept} onChange={(e) => setEnv(env.map((x, j) => (j === i ? { ...x, key: e.target.value } : x)))} placeholder={t('NOM')} />
              <input aria-label={t('Valeur')} value={v.value} onChange={(e) => setEnv(env.map((x, j) => (j === i ? { ...x, value: e.target.value, kept: false } : x)))} placeholder={v.kept ? t('inchangée') : t('valeur')} />
              <button type="button" className="btn btn-ghost" onClick={() => setEnv(env.filter((_, j) => j !== i))} aria-label={t('Retirer la variable')}>
                ✕
              </button>
            </div>
          ))}
          <div>
            <button type="button" className="btn btn-dashed btn-small" onClick={() => setEnv([...env, { key: '', value: '' }])}>
              {t('+ Ajouter une variable')}
            </button>
          </div>
          <small>{t('Chiffrées avant d’être enregistrées. Une valeur laissée vide sur une variable déjà enregistrée reste inchangée.')}</small>
          {canReveal && initial && env.some((v) => v.kept) && (
            <div>
              <button
                type="button"
                className="btn btn-small"
                onClick={async () => {
                  try {
                    const { env: values } = await api.appEnv(initial.id)
                    setEnv(env.map((v) => (v.kept ? { key: v.key, value: values[v.key] ?? '' } : v)))
                  } catch (err) {
                    setError(errorMessage(err))
                  }
                }}
              >
                {t('Afficher les valeurs')}
              </button>
            </div>
          )}
        </div>
      </details>
      <details className="field" open={volumesOpen} onToggle={(e) => setVolumesOpen(e.currentTarget.open)}>
        <summary>
          {t('Volumes')} <span className="muted">{keptCount ? `· ${keptCount}` : `· ${t('aucun')}`}</span>
        </summary>
        <div className="env-list">
          {volumes.map((v, i) => (
            <div className="volume-row" key={i}>
              <input
                className="mono"
                aria-label={t('Dossier gardé')}
                value={v}
                onChange={(e) => editVolumes(volumes.map((x, j) => (j === i ? e.target.value : x)))}
                placeholder="/var/lib/postgresql/data"
              />
              <button type="button" className="btn btn-ghost" onClick={() => editVolumes(volumes.filter((_, j) => j !== i))} aria-label={t('Retirer le volume')}>
                ✕
              </button>
            </div>
          ))}
          {declaredVolumes.filter((d) => !volumes.includes(d)).length > 0 && (
            <span className="chips-row">
              {declaredVolumes
                .filter((d) => !volumes.includes(d))
                .map((d) => (
                  <button key={d} type="button" className="chip mono" onClick={() => editVolumes([...volumes, d])}>
                    + {d}
                  </button>
                ))}
            </span>
          )}
          <div>
            <button type="button" className="btn btn-dashed btn-small" onClick={() => editVolumes([...volumes, ''])}>
              {t('+ Ajouter un volume')}
            </button>
          </div>
          <small>
            {t('Les dossiers du conteneur gardés quand l’app est redéployée (une base de données, des fichiers envoyés…). Le reste repart de zéro.')}
            {declaredVolumes.length > 0 &&
              !volumesTouched &&
              ` ${knownOnly ? t('Proposés pour {image}, d’après sa documentation : modifiez-les si besoin.', { image: imageName }) : fileVolumes.length ? t('Proposés par le Dockerfile.') : t('Proposés par l’image.')}`}
            {declaredVolumes.length === 0 && !sandbox && (
              <>
                {' '}
                {t('L’image n’en indique pas : cherchez le dossier de ses données dans')}{' '}
                {docs ? (
                  <a href={docs} target="_blank" rel="noopener noreferrer">
                    {t('sa documentation')}
                  </a>
                ) : (
                  t('sa documentation')
                )}{' '}
                {t('(souvent appelé « volumes » ou « persistent data »).')}
              </>
            )}
            {sandbox && ` ${t('Le /root d’une sandbox est déjà gardé.')}`}
          </small>
        </div>
      </details>
      <RunUserField value={runUser} onChange={setRunUser} saved={initial} sandbox={sandbox} locked={!!initial?.bindMounts?.length && !canReveal} disabled={busy} />
      <GpuSection value={gpu} onChange={setGpu} nodeId={initial?.nodeId ?? (nodeId || undefined)} disabled={busy} />
      <input
        ref={logoFile}
        type="file"
        accept="image/png,image/jpeg,image/webp,image/gif"
        hidden
        onChange={(e) => {
          const f = e.target.files?.[0]
          e.target.value = ''
          if (f) setCropping(f)
        }}
      />
      {cropping && (
        <ImageCropper
          file={cropping}
          title={t('Cadrer le logo')}
          outWidth={256}
          outHeight={256}
          png
          onCancel={() => setCropping(null)}
          onSave={async (dataUrl) => {
            setLogo(dataUrl)
            setCropping(null)
          }}
        />
      )}
    </Modal>
  )
}

type DetailTab = 'observability' | 'logs' | 'terminal' | 'network' | 'volumes' | 'versions' | 'events' | 'access'

function BindChangeModal({ app, admin, superadmin, onClose, onSubmitted, onRevoked }: { app: App; admin: boolean; superadmin: boolean; onClose: () => void; onSubmitted: (id: number) => void; onRevoked: () => void }) {
  const [nodes, setNodes] = useState<BindNode[]>([])
  const [nodeId, setNodeId] = useState(app.nodeId)
  const [mounts, setMounts] = useState<BindMount[]>(app.bindMounts ?? [])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => { api.bindNodes().then((rows) => setNodes(rows), (err) => setError(errorMessage(err))) }, [])
  async function submit(e: FormEvent) {
    e.preventDefault(); setBusy(true); setError('')
    try {
      const request = await api.createBindChangeRequest({
        change: { resourceId: app.id, resourceType: 'app', nodeId, bindMounts: mounts },
        bindMounts: mounts,
      })
      onSubmitted(request.id)
    } catch (err) { setError(errorMessage(err)); setBusy(false) }
  }
  async function revoke() {
    setBusy(true); setError('')
    try { await api.revokeAppBinds(app.id); onRevoked() } catch (err) { setError(errorMessage(err)); setBusy(false) }
  }
  return <Modal title={t('Modifier les accès de {name}', { name: app.name })} subtitle={app.bindAuthorized ? t('L’accès actuel reste en place jusqu’à validation des modifications.') : t('L’autorisation est révoquée. Demandez explicitement de nouveaux accès pour les rétablir.')} onClose={onClose} onSubmit={submit}>
    <label className="field"><span>{t('Node des chemins')}</span><select value={nodeId} onChange={(e) => setNodeId(Number(e.target.value))}>{nodes.map((n) => <option key={n.id} value={n.id}>{n.name} · {n.online ? t('en ligne') : t('hors ligne')}</option>)}</select></label>
    {mounts.map((m,i) => <div className="panel" key={i}>
      <label className="field"><span>{t('Source sur l’hôte')}</span><input className="mono" value={m.source} onChange={(e) => setMounts(mounts.map((x,j) => j===i ? {...x,source:e.target.value} : x))} required /></label>
      <label className="field"><span>{t('Destination')}</span><input className="mono" value={m.target} onChange={(e) => setMounts(mounts.map((x,j) => j===i ? {...x,target:e.target.value} : x))} required /></label>
      <label className="field"><span>{t('Accès')}</span><select value={m.readOnly?'ro':'rw'} onChange={(e) => setMounts(mounts.map((x,j) => j===i ? {...x,readOnly:e.target.value==='ro'} : x))}><option value="ro">{t('Lecture seule')}</option><option value="rw">{t('Lecture / écriture')}</option></select></label>
      <button type="button" className="link-button" onClick={() => setMounts(mounts.filter((_,j)=>j!==i))}>{t('Retirer')}</button>
    </div>)}
    <button type="button" className="btn" onClick={() => setMounts([...mounts,{source:'',target:'',readOnly:true}])}>{t('Ajouter un montage')}</button>
    {error && <p className="error" role="alert">{error}</p>}
    <p className="muted">{t('Un changement de node ne copie pas les fichiers. Il sera appliqué après validation des chemins sur le node cible.')}</p>
    {(admin || superadmin) && app.bindAuthorized && !app.stackId && <button type="button" className="btn danger" disabled={busy} onClick={revoke}>{t('Révoquer l’autorisation')}</button>}
    <button type="submit" className="btn btn-primary" disabled={busy || !nodeId}>{busy ? t('Envoi…') : superadmin ? t('Valider les accès') : t('Soumettre au superadmin')}</button>
  </Modal>
}

function AppDetail({
  app,
  admin,
  superadmin,
  userId,
  nodes,
  onChange,
  go,
  openTab,
}: {
  app: App
  admin: boolean
  superadmin: boolean
  userId: number
  nodes: Node[]
  onChange: () => void
  go: (path: string) => void
  openTab?: DetailTab // #/apps/3/network opens the Réseau tab
}) {
  const [full, setFull] = useState<App | null>(null)
  const [editing, setEditing] = useState(false)
  const [tab, setTab] = useState<DetailTab>(openTab ?? 'observability')
  const [choosingLogo, setChoosingLogo] = useState(false)
  const [moving, setMoving] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [changingBinds, setChangingBinds] = useState(false)
  const [deleting, setDeleting] = useState(false)

  useEffect(() => {
    api.app(app.id).then(setFull).catch((err) => setError(errorMessage(err)))
  }, [app.id, app.updatedAt])

  async function run(action: () => Promise<unknown>): Promise<boolean> {
    setBusy(true)
    setError('')
    try {
      await action()
      onChange()
      return true
    } catch (err) {
      setError(errorMessage(err))
      return false
    } finally {
      setBusy(false)
    }
  }

  // Changes one setting of the app, keeping the rest of its configuration as it is (variables by name).
  function saveConfig(full: App, change: { port?: number; memoryMb?: number }) {
    return run(async () =>
      setFull(
        await api.updateApp(app.id, {
          image: full.dockerfile ? '' : full.image,
          dockerfile: full.dockerfile ?? '',
          github: full.github,
          port: change.port ?? full.port,
          memoryMb: change.memoryMb ?? full.memoryMb,
          cpuReservation: full.cpuReservation,
          env: {},
          keepEnv: full.envKeys,
          volumes: full.volumes.filter((v) => !v.builtin).map((v) => v.path),
          gpu: full.gpu,
          user: full.user,
        }),
      ),
    )
  }

  const [memoryDraft, setMemoryDraft] = useState<string | null>(null)
  const memoryValue = Number(memoryDraft)
  const memoryValid = Number.isInteger(memoryValue) && memoryValue >= 64 && memoryValue <= 16384

  const tone = appTone(app)
  const bindsRevoked = !!app.bindMounts?.length && !app.bindAuthorized
  // No role: the owner or an admin. A viewer only reads; a contributor runs and edits, without the owner's rights.
  const isOwner = !app.role
  const canWrite = app.role !== 'viewer'
  const [redeploying, startRedeploy] = useRedeploy(['pending', 'pulling', 'building', 'creating', 'deploying'].includes(app.state))

  return (
    <div className="detail">
      <aside className="panel detail-side">
        {/* A service goes back to its project, not to the list it is not in. */}
        <a href={app.stackId ? `#/projects/${app.stackId}` : '#/apps'} className="back-link">
          {app.stackId ? t('← Projet') : t('← Apps')}
        </a>
        <div className="detail-title">
          <button type="button" className="logo-button" disabled={!canWrite} onClick={() => setChoosingLogo(true)} aria-label={t('Changer le logo')} title={t('Changer le logo')}>
            <AppLogo url={app.logo.url} color={app.logo.color} name={app.name} size={52} />
            <span className="logo-edit" aria-hidden="true">
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round">
                <path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z" />
              </svg>
            </span>
          </button>
          <div>
            <h1>{app.name}</h1>
            <span className={`state-line state-${tone}`}>
              <Dot tone={tone} />
              {stateText(app)}
              {app.state === 'running' && app.startedAt ? ` ${t('depuis {time}', { time: upFor(app.startedAt) })}` : ''}
            </span>
          </div>
        </div>

        {app.stackId ? (
          <div className="banner">
            <span>
              {t('Service')} <strong>{app.service}</strong> {t('du')} <a href={`#/projects/${app.stackId}`}>{t('projet')}</a>
              {app.kind === 'job' ? t(' : un job, lancé une fois par version') : ''}. {t('Sa configuration vient du docker-compose.yml du projet.')}
            </span>
          </div>
        ) : null}
        {app.waitingFor ? (
          <div className="banner banner-warn">
            <span className="dot dot-warn" />
            <span>{app.state === 'waiting' ? t('Attend : {what}', { what: app.waitingFor }) : t('La nouvelle version attend : {what}', { what: app.waitingFor })}</span>
          </div>
        ) : null}

        {app.kind === 'service' || app.kind === 'job' ? null : app.kind === 'sandbox' ? (
          <div className="ssh-box">
            <span className="muted">{t('Se connecter en SSH')}</span>
            {app.ssh ? <CopyField value={app.ssh} /> : <span>{t('Passerelle SSH désactivée : utilisez l’onglet Terminal.')}</span>}
            <small className="muted">
              {t('Avec une clé de')} <a href="#/profile/ssh">{t('Mon profil › Clés SSH')}</a>. {t('Ou l’onglet Terminal, ici même.')}
            </small>
          </div>
        ) : app.url ? (
          <a className="btn btn-primary btn-block" href={app.url} target="_blank" rel="noopener noreferrer">
            {t('Ouvrir {name}', { name: app.url.replace(/^https?:\/\//, '') })}
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
              <path d="M7 17 17 7M8 7h9v9" />
            </svg>
          </a>
        ) : (
          <p className="hint">
            {app.hostPort
              ? t('Publiée sur le port {port} du node {node}. Renseignez l’IP du node (Nodes › Réseau) ou un domaine (Réglages) pour avoir un lien.', { port: app.hostPort, node: app.nodeName })
              : t('Pas encore d’adresse : configurez un domaine dans Réglages › Domaine des apps.')}
          </p>
        )}

        <div className="node-line">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <rect x="3" y="4" width="18" height="7" rx="2" />
            <rect x="3" y="13" width="18" height="7" rx="2" />
            <path d="M7 7.5h.01M7 16.5h.01" />
          </svg>
          <span className="node-line-text">
            <small className="muted">{t('Tourne sur')}</small>
            <strong>{app.nodeName}</strong>
          </span>
          {admin && !app.stackId && (
            <button type="button" className="btn btn-small" disabled={busy || !!app.movingFrom} onClick={() => setMoving(true)} title={t('Changer de node')}>
              {t('Changer')}
            </button>
          )}
        </div>

        {app.movingFrom ? (
          <div className="banner banner-warn">
            <span className="dot dot-warn" />
            <span>
              {t('Déplacement depuis {from} : il continue de la servir jusqu’à ce qu’elle soit en ligne sur {to}.', { from: nodes.find((n) => n.id === app.movingFrom)?.name ?? t('l’ancien node'), to: app.nodeName })}
            </span>
          </div>
        ) : null}
        {/* The app listens elsewhere than its setting says: visitors get Bad Gateway until the port is fixed. */}
        {app.kind === 'web' && app.state === 'running' && app.listeningPorts?.length && !app.listeningPorts.includes(app.port) ? (
          <div className="banner banner-warn">
            <span className="dot dot-warn" />
            <span>
              {t('L’app écoute sur le port {ports}, pas sur le {port} de sa configuration : ses visiteurs tombent sur « Bad Gateway ».', { ports: app.listeningPorts.join(', '), port: app.port })}{' '}
              {full && canWrite &&
                app.listeningPorts.slice(0, 3).map((p) => (
                  <button
                    key={p}
                    type="button"
                    className="link-button"
                    disabled={busy}
                    onClick={() => saveConfig(full, { port: p })}
                  >
                    {t('Utiliser {port}', { port: p })}
                  </button>
                ))}
            </span>
          </div>
        ) : null}
        {app.crashSuspended && !app.running && (
          <div className="banner banner-down">
            <span className="dot dot-down" />
            <span>
              {t('Forgeyard l’a arrêtée après plusieurs crashs en quelques minutes. Regardez les logs et les événements, corrigez, puis cliquez sur Démarrer.')}
            </span>
          </div>
        )}
        {app.suspended && (
          <div className="banner banner-warn">
            <span className="dot dot-warn" />
            {t('Les apps de {name} sont suspendues par un admin.', { name: app.ownerName })}
          </div>
        )}
        {app.error && <p className="error">{app.error}</p>}

        {!!app.bindMounts?.length && <section className="field">
          <h3>{t('Accès aux fichiers hôtes')}</h3>
          <p>{app.bindAuthorized ? t('Autorisation approuvée') : t('Autorisation révoquée')}</p>
          <HostAccessProblems app={app} />
          {app.bindAccess?.some((a) => a.read === 'unknown' || a.write === 'unknown') && <p className="hint">{t('Les droits de l’app sur ces dossiers n’ont pas pu être vérifiés.')}</p>}
          {bindsRevoked && <p className="hint">{app.state === 'node-offline'
            ? t('Node hors ligne : l’arrêt sera appliqué à sa reconnexion et reste à confirmer.')
            : ['stopped', 'exited', 'finished', 'completed'].includes(app.state)
              ? t('Conteneur arrêté. Le redémarrage avec ces montages est bloqué.')
              : t('Arrêt demandé. État observé : {state}.', { state: stateText(app) })}</p>}
          <ul>{app.bindMounts.map((m, i) => <li key={i}><code>{m.source}</code> → <code>{m.target}</code> · {m.readOnly ? t('lecture seule') : t('lecture / écriture')}</li>)}</ul>
          {(admin || superadmin || app.ownerId === userId) && !app.stackId && <button type="button" className="btn" disabled={busy} onClick={() => setChangingBinds(true)}>{t('Gérer les dossiers du node')}</button>}
        </section>}
        {changingBinds && <BindChangeModal app={app} admin={admin} superadmin={superadmin} onClose={() => setChangingBinds(false)} onRevoked={() => { setChangingBinds(false); onChange() }} onSubmitted={(id) => { setChangingBinds(false); go(`support/bind/${id}`) }} />}

        <dl className="kv">
          <dt>{t('Conteneur Docker')}</dt>
          <dd className="mono">forgeyard-app-{app.id}</dd>
          <dt>Image</dt>
          <dd className="mono">{app.image}</dd>
          {full?.github && (
            <>
              <dt>GitHub</dt>
              <dd className="mono">
                {full.github.repo} · {full.github.branch} · {full.github.commit?.slice(0, 7)}
              </dd>
            </>
          )}
          {app.kind === 'web' && (
            <>
              <dt>Port</dt>
              <dd>{app.port}</dd>
            </>
          )}
          {app.kind !== 'sandbox' && app.ssh && (
            <>
              <dt>SSH</dt>
              <dd className="mono" title={t('Avec une clé de Mon profil › Clés SSH')}>
                {app.ssh}
              </dd>
            </>
          )}
          {app.sftp && (
            <>
              <dt>SFTP</dt>
              <dd className="mono" title={t('Les fichiers du conteneur, avec une clé de Mon profil › Clés SSH (scp aussi)')}>
                {app.sftp}
              </dd>
            </>
          )}
          <dt>{t('Mémoire')}</dt>
          <dd>
            {memoryDraft === null ? (
              <>
                {t('{n} Mo max.', { n: app.memoryMb })}{' '}
                {full && canWrite && (!app.stackId || app.service) && (
                  <button
                    type="button"
                    className="link-button"
                    disabled={busy}
                    onClick={() => setMemoryDraft(String(full.memoryMb))}
                    title={app.stackId ? t('Écrit mem_limit dans le docker-compose.yml du projet') : undefined}
                  >
                    {t('Modifier')}
                  </button>
                )}
              </>
            ) : (
              <form
                className="memory-edit"
                onSubmit={async (e) => {
                  e.preventDefault()
                  if (!full || !memoryValid) return
                  // A service's configuration lives in its project's compose file: the server rewrites it there.
                  const saved =
                    app.stackId && app.service
                      ? await run(() => api.setStackServiceMemory(app.stackId!, app.service!, memoryValue))
                      : await saveConfig(full, { memoryMb: memoryValue })
                  if (saved) setMemoryDraft(null)
                }}
              >
                <input
                  type="number"
                  min={64}
                  max={16384}
                  step={64}
                  value={memoryDraft}
                  onChange={(e) => setMemoryDraft(e.target.value)}
                  aria-label={t('Mémoire maximale en Mo')}
                  autoFocus
                  required
                />{' '}
                {t('Mo')}{' '}
                <button type="submit" className="btn btn-small" disabled={busy || !memoryValid} title={t('Le conteneur est recréé avec la nouvelle limite')}>
                  {t('Enregistrer')}
                </button>{' '}
                <button type="button" className="link-button" disabled={busy} onClick={() => setMemoryDraft(null)}>
                  {t('Annuler')}
                </button>
              </form>
            )}
          </dd>
          {!!app.cpuReservation && (
            <>
              <dt>{t('CPU réservé')}</dt>
              <dd>{t('{n} cœurs', { n: formatNumber(app.cpuReservation) })}</dd>
            </>
          )}
          {app.gpu && (
            <>
              <dt>GPU</dt>
              <dd>{app.gpuNames?.length ? app.gpuNames.join(', ') : app.gpu.all ? t('tous les GPU du node') : app.gpu.ids?.join(', ')}</dd>
            </>
          )}
          {(app.runAs || app.user) && (
            <>
              <dt>{t('Utilisateur')}</dt>
              <dd className="mono">{app.runAs || app.user}</dd>
            </>
          )}
          <dt>{t('Données')}</dt>
          <dd>
            {app.stackId ? (
              <a href={`#/projects/${app.stackId}`}>{t('volumes du projet')}</a>
            ) : app.volumes.length ? (
              <span className="volume-list">
                {app.volumes.map((v) => (
                  <span key={v.path}>
                    <span className="mono">{v.path}</span>
                    {v.sizeBytes >= 0 && <span className="muted"> · {formatBytes(v.sizeBytes)}</span>}
                  </span>
                ))}
              </span>
            ) : (
              <span className="muted" title={t('Ajoutez un volume dans Configuration pour garder un dossier')}>
                {t('non gardées au redéploiement')}
              </span>
            )}
          </dd>
          <dt>{t('Propriétaire')}</dt>
          <dd>
            <OwnerChip id={app.ownerId} name={app.ownerName} />
          </dd>
        </dl>
        {isOwner && (
          <div className="setting-row small-setting">
            <span className="header-title">
              <strong>{t('Visible sur le profil')}</strong>
              <span className="muted"> {t('de {name}', { name: app.ownerName })}</span>
            </span>
            <Switch checked={app.public} disabled={busy} onChange={(v) => run(() => api.setAppPublic(app.id, v))} label={t('Visible sur le profil du propriétaire')} />
          </div>
        )}
        {app.role && (
          <p className="muted">
            <RoleBadge role={app.role} via={app.via} /> {canWrite ? t('Vous pouvez la déployer et la configurer.') : t('Vous la consultez en lecture seule.')}
          </p>
        )}

        {error && <p className="error">{error}</p>}
        {/* Running: stop or redeploy it. Stopped: starting it deploys it afresh, so it is the only action. */}
        <div className="detail-actions" hidden={!canWrite}>
          {app.running ? (
            <>
              <button type="button" className="btn" disabled={busy} onClick={() => run(() => api.appAction(app.id, 'stop'))}>
                {t('Arrêter')}
              </button>
              <button
                type="button"
                className={`btn ${redeploying ? 'btn-busy' : ''}`}
                aria-busy={redeploying}
                disabled={busy || redeploying || app.suspended || bindsRevoked}
                onClick={() => {
                  startRedeploy()
                  run(() => api.appAction(app.id, 'redeploy'))
                }}
              >
                {t('Redéployer')}
              </button>
            </>
          ) : (
            <button
              type="button"
              className="btn btn-primary detail-actions-wide"
              disabled={busy || app.suspended || bindsRevoked}
              title={bindsRevoked ? t('L’autorisation de bind mounts est révoquée') : app.suspended ? t('Les apps de ce compte sont suspendues') : undefined}
              onClick={() => run(() => api.appAction(app.id, 'start'))}
            >
              {t('Démarrer')}
            </button>
          )}
          {app.stackId ? (
            <a className="btn detail-actions-wide" href={`#/projects/${app.stackId}`}>
              {t('Configuration du projet')}
            </a>
          ) : (
            <button type="button" className="btn detail-actions-wide" disabled={busy || !full} onClick={() => setEditing(true)}>
              {t('Configuration')}
            </button>
          )}
        </div>
        <button
          type="button"
          hidden={!!app.stackId || !isOwner}
          className="link-button danger-link"
          disabled={busy}
          onClick={() => {
            if (window.confirm(deleteQuestion(app))) {
              setDeleting(true)
              run(async () => {
                try {
                  await api.deleteApp(app.id)
                } catch (err) {
                  setDeleting(false)
                  throw err
                }
                go('apps')
              })
            }
          }}
        >
          {deleting ? t('Suppression…') : t('Supprimer l’app…')}
        </button>
      </aside>

      <main className="detail-main">
        <DetailTabs tab={tab} onTab={setTab} label={t('Vues de l’app')} withTerminal={isOwner} withNetwork withVolumes={!app.stackId && app.volumes.length > 0} withVersions={!app.stackId} withAccess />
        {tab === 'observability' && (
          <Observability
            m={{
              key: `app-${app.id}`,
              load: () => api.appUsage(app.id),
              running: app.state === 'running',
              cpuPercent: app.cpuPercent,
              cpuCores: app.cpuCores,
              cpuLimit: app.cpuLimit,
              memoryUsedBytes: app.memoryUsedBytes,
              memoryLimitBytes: app.memoryMb * 1024 * 1024,
              lifecycle: true,
              restartCount: app.restartCount,
              startedAt: app.startedAt,
            }}
          />
        )}
        {tab === 'logs' && <Logs url={`/api/apps/${app.id}/logs`} />}
        {tab === 'terminal' &&
          (app.state === 'running' ? (
            <Suspense fallback={<div className="empty-state">{t('Chargement du terminal…')}</div>}>
              <Terminal path={`/api/apps/${app.id}/terminal`} />
            </Suspense>
          ) : (
            <div className="empty-state">{t('L’app doit être en ligne pour ouvrir un terminal.')}</div>
          ))}
        {tab === 'network' && <AppNetworkTab app={app} onChange={onChange} />}
        {tab === 'volumes' && <AppVolumes app={app} onChange={onChange} />}
        {tab === 'versions' && <Versions app={app} canRestore={canWrite} onChange={onChange} />}
        {tab === 'events' && <Events eventsKey={`app-${app.id}`} load={() => api.appEvents(app.id)} />}
        {tab === 'access' && <Access kind="apps" id={app.id} name={app.name} owner={isOwner} onTransferred={() => go('apps')} />}
      </main>

      {moving && (
        <MoveApp
          app={app}
          onClose={() => setMoving(false)}
          onMoved={() => {
            setMoving(false)
            onChange()
          }}
        />
      )}
      {choosingLogo && (
        <LogoChooser
          name={app.name}
          logo={app.logo}
          autoPreview={<AppLogo url={app.logo.autoUrl} name={app.name} size={48} />}
          autoText={
            app.logo.autoUrl ? (
              <>{t('Le logo de l’image sur Docker Hub, ou celui de son éditeur. Sans logo trouvé, l’initiale.')}</>
            ) : (
              <>{t('Cette image ne vient pas de Docker Hub : l’initiale est utilisée.')}</>
            )
          }
          save={(body) => api.setAppLogo(app.id, body)}
          onClose={() => setChoosingLogo(false)}
          onSaved={() => {
            setChoosingLogo(false)
            onChange()
          }}
        />
      )}
      {editing && full && (
        <AppFormModal
          title={t('Configuration de {name}', { name: app.name })}
          submitLabel={t('Enregistrer et redéployer')}
          initial={full}
          canReveal={!app.role}
          onClose={() => setEditing(false)}
          onSubmit={async (input) => {
            setFull(await api.updateApp(app.id, input))
            setEditing(false)
            onChange()
          }}
        />
      )}
    </div>
  )
}

/**
 * A GPU the app may use: its use and its memory over the last hour. Docker does not measure GPUs per
 * container: these are the whole GPU's, shared with the other apps that use it.
 */
function GpuPanel({ gpu }: { gpu: NonNullable<AppUsage['gpus']>[number] }) {
  const last = gpu.samples[gpu.samples.length - 1]
  const total = last?.memTotal || gpu.memoryBytes || 0
  const times = gpu.samples.map((s) => s.t)
  return (
    <section className="panel chart-panel">
      <div className="chart-head">
        <h2>GPU</h2>
        <span className="muted">
          #{gpu.index} {gpu.name} · {t('le GPU entier, partagé avec les autres apps qui l’utilisent')}
        </span>
      </div>
      {last && gpu.samples.length >= 2 ? (
        <p className="gpu-now">
          <strong>{Math.round(last.util)} %</strong> {t('d’utilisation · mémoire {size}', { size: formatBytes(last.mem) })}
          {total ? ` / ${formatBytes(total)}` : ''}
          {last.temp ? ` · ${Math.round(last.temp)} °C` : ''}
          {last.power ? ` · ${Math.round(last.power)} W` : ''}
        </p>
      ) : (
        <p className="muted gpu-now">{t('Pas encore assez de mesures : elles arrivent quand l’app tourne, toutes les 15 s.')}</p>
      )}
      {gpu.samples.length >= 2 && (
        <>
          <AreaChart values={gpu.samples.map((s) => s.util)} times={times} format={(v) => `${v.toFixed(0)} %`} max={100} color="var(--up)" label={t('Utilisation du GPU sur la dernière heure')} timeFormat={timeFormat} />
          <AreaChart
            values={gpu.samples.map((s) => s.mem)}
            times={times}
            format={(v) => formatBytes(v) + (total ? ` (${Math.round((v / total) * 100)} %)` : '')}
            max={total || undefined}
            color="var(--warn)"
            label={t('Mémoire du GPU sur la dernière heure')}
            timeFormat={timeFormat}
          />
        </>
      )}
    </section>
  )
}

/** A GPU's name and memory, e.g. "#0 NVIDIA GeForce RTX 4070 SUPER · 12 Go". */
function gpuLabel(g: { index: number; name: string; memoryBytes?: number }): string {
  return `#${g.index} ${g.name}${g.memoryBytes ? ` · ${formatBytes(g.memoryBytes)}` : ''}`
}

/**
 * Ressources matérielles: whether the app may use GPUs of its node, all or one. The node is the app's own,
 * the one an admin picked, or else the first node that can give GPUs (where the app will then go).
 */
function GpuSection({ value, onChange, nodeId, disabled }: { value?: GpuRequest; onChange: (g?: GpuRequest) => void; nodeId?: number; disabled?: boolean }) {
  const [nodesGpus, setNodesGpus] = useState<(NodeGpus & { nodeId: number; nodeName: string })[] | null>(null)
  const [open, setOpen] = useState(!!value)
  useEffect(() => {
    if (open) api.gpus().then(setNodesGpus, () => setNodesGpus([]))
  }, [open])
  const node = nodeId ? nodesGpus?.find((n) => n.nodeId === nodeId) : (nodesGpus?.find((n) => n.status === 'ok') ?? nodesGpus?.[0])
  const usable = node?.status === 'ok'
  const choice = !value ? '' : value.all ? 'all' : (value.ids?.[0] ?? '')
  const summary = !value ? t('aucun GPU') : value.all ? t('tous les GPU du node') : t('1 GPU')

  let state: ReactNode = null
  if (nodesGpus && !usable) {
    const why = (n: NodeGpus & { nodeName: string }) =>
      n.status === '' ? t('vérification en cours') : n.status === 'unsupported' ? n.error || t('Docker ne donne pas de GPU aux conteneurs') : t('vérification impossible : {error}', { error: n.error ?? '' })
    state = (
      <div className="gpu-none">
        <strong>{nodeId ? t('Le node {name} ne peut pas donner de GPU à ses conteneurs.', { name: node?.nodeName ?? '' }) : t('Aucun node en ligne ne peut donner de GPU à ses conteneurs.')}</strong>
        {(nodeId ? (node ? [node] : []) : nodesGpus).map((n) => (
          <small key={n.nodeId}>
            {n.nodeName} : {why(n)}
          </small>
        ))}
        <small>{t('Il faut un GPU NVIDIA, son pilote et le NVIDIA Container Toolkit (inclus dans Docker Desktop avec WSL2). Nodes › Vérifier relance la détection.')}</small>
      </div>
    )
  }

  return (
    <details className="field" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>
        {t('Ressources matérielles')} <span className="muted">· {summary}</span>
      </summary>
      <div className="env-list">
        <div className="setting-row small-setting">
          <span className="header-title">
            <strong>{t('Utiliser un GPU')}</strong>
            <span className="muted"> NVIDIA</span>
          </span>
          <Switch
            checked={!!value}
            disabled={disabled || (!value && !usable)}
            onChange={(on) => onChange(on ? { vendor: 'nvidia', all: true } : undefined)}
            label={t('Utiliser un GPU')}
          />
        </div>
        {!nodesGpus && open && <small className="muted">{t('Lecture des GPU des nodes…')}</small>}
        {state}
        {value && usable && node && (
          <div className="gpu-choice" role="radiogroup" aria-label="GPU">
            <label className={`check ${choice === 'all' ? 'on' : ''}`}>
              <input type="radio" name="gpu" checked={choice === 'all'} onChange={() => onChange({ vendor: 'nvidia', all: true })} disabled={disabled} />
              <span>
                {t('Tous les GPU du node {name}', { name: node.nodeName })}
                <small>{node.gpus.length ? node.gpus.map(gpuLabel).join(' · ') : t('le node n’a pas pu les lister')}</small>
              </span>
            </label>
            {node.gpus.map((g) => (
              <label key={g.id} className={`check ${choice === g.id ? 'on' : ''}`}>
                <input type="radio" name="gpu" checked={choice === g.id} onChange={() => onChange({ vendor: 'nvidia', all: false, ids: [g.id] })} disabled={disabled} />
                <span>
                  {gpuLabel(g)}
                  <small className="mono">{g.id}</small>
                </span>
              </label>
            ))}
          </div>
        )}
        <small>
          {t('Un accès, pas une réservation : d’autres apps peuvent utiliser le même GPU et sa mémoire en même temps.')}
          {value && !nodeId && node && usable ? ` ${t('L’app ira sur le node {name}, qui a ce GPU.', { name: node.nodeName })}` : ''}
        </small>
      </div>
    </details>
  )
}

/** What the observability view shows: the current measures, and how to load the last hour. */
type Measures = {
  key: string
  load: () => Promise<AppUsage>
  running: boolean
  cpuPercent?: number // in percent of one core
  cpuCores?: number // the node's cores
  cpuLimit?: number // the container's limit in cores, 0 or none without one
  memoryUsedBytes?: number
  memoryLimitBytes?: number
  // Restarts and start time are known for Forgeyard's apps only.
  lifecycle?: boolean
  restartCount?: number
  startedAt?: number
}

const cores = (n: number) => {
  const shown = formatNumber(n, { maximumFractionDigits: n < 10 ? 2 : 1 })
  return n >= 2 ? t('{n} cœurs', { n: shown }) : t('{n} cœur', { n: shown })
}

/**
 * CPU is measured in percent of one core, as docker stats shows it: 908 % is 9.08 cores busy. It is shown in
 * cores, with what the container may use: its CPU limit, or else the whole machine (Forgeyard sets no limit).
 */
function cpuCapacity(m: Measures): { cores: number; of: string } | null {
  if (m.cpuLimit) return { cores: m.cpuLimit, of: t('de sa limite ({cores})', { cores: cores(m.cpuLimit) }) }
  if (m.cpuCores) return { cores: m.cpuCores, of: t('de la machine ({cores})', { cores: cores(m.cpuCores) }) }
  return null
}

const timeFormat = (unix: number) => formatTime(unix, { hour: '2-digit', minute: '2-digit', second: '2-digit' })

function Observability({ m }: { m: Measures }) {
  const [usage, setUsage] = useState<AppUsage | null>(null)

  useEffect(() => {
    const load = () => m.load().then(setUsage, () => {})
    load()
    const id = setInterval(load, USAGE_POLL_MS)
    return () => clearInterval(id)
  }, [m.key])

  // No memory means no measure: the agent could not read the container's use.
  const measured = m.running && !!m.memoryUsedBytes
  const limit = usage?.memoryLimitBytes || m.memoryLimitBytes || 0
  const samples = usage?.samples ?? []
  const times = samples.map((s) => s.t)
  const capacity = cpuCapacity(m)

  return (
    <>
      <div className="tiles">
        <div className="tile">
          <div className="k">CPU</div>
          <div className="v">{measured ? cores((m.cpuPercent ?? 0) / 100) : '–'}</div>
          {measured && (
            <small className="tile-sub" title={t('Comme docker stats : 100 % = un cœur entier')}>
              {t('{n} % d’un cœur', { n: (m.cpuPercent ?? 0).toFixed(0) })}
              {capacity && ` · ${Math.round((m.cpuPercent ?? 0) / capacity.cores)} % ${capacity.of}`}
            </small>
          )}
        </div>
        <div className="tile">
          <div className="k">{t('Mémoire')}</div>
          <div className="v">
            {measured ? formatBytes(m.memoryUsedBytes!) : '–'} {limit > 0 && <small>/ {formatBytes(limit)}</small>}
          </div>
        </div>
        {m.lifecycle && (
          <>
            <div className="tile">
              <div className="k">{t('Redémarrages')}</div>
              <div className={`v ${m.restartCount ? 'v-down' : ''}`}>{m.restartCount ?? 0}</div>
            </div>
            <div className="tile">
              <div className="k">{t('Démarrée')}</div>
              <div className="v v-small">{m.running && m.startedAt ? since(m.startedAt) : '–'}</div>
            </div>
          </>
        )}
      </div>
      {m.running && !measured && (
        <p className="hint">
          {t('Pas de mesure pour l’instant. Si ça dure, Docker ne fournit pas l’utilisation de ce conteneur sur ce node : vérifiez avec')}{' '}
          <code>docker stats --no-stream</code> {t('sur la machine.')}
        </p>
      )}
      <section className="panel chart-panel">
        <div className="chart-head">
          <h2>CPU</h2>
          <span className="muted">
            {t('dernière heure · en cœurs (moyenne par 15 s)')}{capacity ? ` · ${t('capacité {cores}', { cores: cores(capacity.cores) })}` : ''}
          </span>
        </div>
        <AreaChart
          values={samples.map((s) => s.cpu / 100)}
          times={times}
          format={(v) => cores(v) + (capacity ? ` (${Math.round((v / capacity.cores) * 100)} % ${capacity.of})` : '')}
          max={0.05}
          reference={capacity ? { value: capacity.cores, label: cores(capacity.cores) } : undefined}
          label={t('CPU sur la dernière heure')}
          timeFormat={timeFormat}
        />
      </section>
      {usage?.gpus?.map((g) => <GpuPanel key={g.id} gpu={g} />)}
      <section className="panel chart-panel">
        <div className="chart-head">
          <h2>{t('Mémoire')}</h2>
          <span className="muted">{t('dernière heure')}{limit > 0 ? ` · ${t('limite {size}', { size: formatBytes(limit) })}` : ''}</span>
        </div>
        <AreaChart
          values={samples.map((s) => s.mem)}
          times={times}
          format={(v) => formatBytes(v) + (limit > 0 ? ` (${t('{n} % de la limite', { n: Math.round((v / limit) * 100) })})` : '')}
          max={limit || undefined}
          color="var(--warn)"
          label={t('Mémoire sur la dernière heure')}
          timeFormat={timeFormat}
        />
      </section>
    </>
  )
}

export function Events({ eventsKey, load }: { eventsKey: string; load: () => Promise<AppEvent[]> }) {
  const [events, setEvents] = useState<AppEvent[] | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    const fetch = () =>
      load().then(
        (e) => {
          setEvents(e)
          setError('')
        },
        (err) => setError(errorMessage(err)),
      )
    fetch()
    const id = setInterval(fetch, POLL_MS * 2)
    return () => clearInterval(id)
  }, [eventsKey])

  if (error) return <p className="error">{error}</p>
  if (!events) return null
  if (events.length === 0) return <div className="empty-state">{t('Aucun événement pour le moment : démarrages, arrêts, crashs et changements s’afficheront ici.')}</div>
  const tones = { info: '', success: 'up', warning: 'warn', error: 'down' }
  return (
    <ol className="panel events">
      {events.map((e, i) => (
        <li key={i}>
          <time dateTime={new Date(e.at * 1000).toISOString()}>
            {formatDateTime(e.at, { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })}
          </time>
          <Dot tone={tones[e.kind]} />
          <span>{e.message}</span>
        </li>
      ))}
    </ol>
  )
}

function DetailTabs({
  tab,
  onTab,
  label,
  withTerminal,
  withNetwork,
  withVolumes,
  withVersions,
  withAccess,
}: {
  tab: DetailTab
  onTab: (tab: DetailTab) => void
  label: string
  withTerminal?: boolean
  withNetwork?: boolean
  withVolumes?: boolean
  withVersions?: boolean
  withAccess?: boolean
}) {
  return (
    <div className="segmented" role="tablist" aria-label={label}>
      {(
        [
          ['observability', t('Observabilité')],
          ['logs', t('Logs')],
          ...(withTerminal ? ([['terminal', t('Terminal')]] as const) : []),
          ...(withNetwork ? ([['network', t('Réseau')]] as const) : []),
          ...(withVolumes ? ([['volumes', t('Volumes et sauvegardes')]] as const) : []),
          ...(withVersions ? ([['versions', t('Versions')]] as const) : []),
          ['events', t('Événements')],
          ...(withAccess ? ([['access', t('Accès')]] as const) : []),
        ] as const
      ).map(([value, text]) => (
        <button key={value} type="button" role="tab" aria-selected={tab === value} className={tab === value ? 'on' : ''} onClick={() => onTab(value)}>
          {text}
        </button>
      ))}
    </div>
  )
}

function ContainerDetail({ container: c, superadmin, onChange, go }: { container: Container; superadmin: boolean; onChange: () => void; go: (path: string) => void }) {
  const [tab, setTab] = useState<DetailTab>('observability')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const tone = containerTone(c)
  // Running, or about to again (a restart loop, a pause): it can be stopped or restarted.
  const up = c.state === 'running' || c.state === 'restarting' || c.state === 'paused'

  async function act(action: 'start' | 'stop' | 'restart') {
    setBusy(true)
    setError('')
    try {
      await api.containerAction(c, action)
      // The node reports the new state within a few seconds.
      setTimeout(onChange, 1500)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="detail">
      <aside className="panel detail-side">
        <a href="#/apps" className="back-link" onClick={() => go('apps')}>
          {t('← Apps')}
        </a>
        <div className="detail-title">
          <AppLogo url={c.logoUrl} name={c.name} size={52} />
          <div>
            <h1>
              {c.name} <span className="badge">{t('externe')}</span>
            </h1>
            <span className={`state-line state-${tone}`}>
              <Dot tone={tone} />
              {c.status}
            </span>
          </div>
        </div>
        <p className="hint">{t('Conteneur lancé hors de Forgeyard (à la main, par docker compose…). Il appartient au superadmin.')}</p>
        <dl className="kv">
          <dt>Image</dt>
          <dd className="mono">{c.image}</dd>
          <dt>Node</dt>
          <dd>{c.nodeName}</dd>
          <dt>Ports</dt>
          <dd>{c.ports.length ? c.ports.join(', ') : t('aucun publié')}</dd>
          {c.composeProject && (
            <>
              <dt>Compose</dt>
              <dd>{c.composeProject}</dd>
            </>
          )}
          <dt>{t('Propriétaire')}</dt>
          <dd>{c.ownerName}</dd>
        </dl>
        {error && <p className="error">{error}</p>}
        {superadmin ? (
          <div className="detail-actions">
            {/* Restarting only means something for a container that runs; a stopped or crashed one starts. */}
            {up ? (
              <>
                <button type="button" className="btn" disabled={busy} onClick={() => act('stop')}>
                  {t('Arrêter')}
                </button>
                <button type="button" className="btn" disabled={busy} onClick={() => act('restart')}>
                  {t('Redémarrer')}
                </button>
              </>
            ) : (
              <button type="button" className="btn btn-primary detail-actions-wide" disabled={busy} onClick={() => act('start')}>
                {t('Démarrer')}
              </button>
            )}
          </div>
        ) : (
          <p className="muted">{t('Seul le superadmin peut agir sur ce conteneur.')}</p>
        )}
      </aside>
      <main className="detail-main">
        <DetailTabs tab={tab} onTab={setTab} label={t('Vues du conteneur')} withTerminal={superadmin} />
        {tab === 'observability' && (
          <Observability
            m={{
              key: `c-${c.nodeId}-${c.name}`,
              load: () => api.containerUsage(c),
              running: c.state === 'running',
              cpuPercent: c.cpuPercent,
              cpuCores: c.cpuCores,
              cpuLimit: c.cpuLimit,
              memoryUsedBytes: c.memoryUsedBytes,
            }}
          />
        )}
        {tab === 'logs' &&
          (superadmin ? (
            <Logs url={`/api/admin/nodes/${c.nodeId}/containers/${c.id}/logs`} />
          ) : (
            <div className="empty-state">{t('Les logs des conteneurs externes sont réservés au superadmin.')}</div>
          ))}
        {tab === 'terminal' &&
          (c.state === 'running' ? (
            <Suspense fallback={<div className="empty-state">{t('Chargement du terminal…')}</div>}>
              <Terminal path={`/api/admin/nodes/${c.nodeId}/containers/${c.id}/terminal`} />
            </Suspense>
          ) : (
            <div className="empty-state">{t('Le conteneur doit être en marche pour ouvrir un terminal.')}</div>
          ))}
        {tab === 'events' && <Events eventsKey={`c-${c.nodeId}-${c.name}`} load={() => api.containerEvents(c)} />}
      </main>
    </div>
  )
}

type LogLine = { text: string; stderr?: boolean; time?: string }

// Docker puts the time of each line in front of it (timestamps=1): 2026-10-10T14:03:22.123456789Z text.
const stamped = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.\d+)?Z ([\s\S]*)$/

function splitTime(text: string): { time?: string; text: string } {
  const m = stamped.exec(text)
  if (!m) return { text }
  const d = new Date(m[1] + 'Z')
  const time = formatDateTime(d.getTime() / 1000, { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' })
  return { time, text: m[2] }
}

const RECONNECT_MS = 2000

/**
 * Live output of a container, through server-sent events. While "live" is on, the stream comes back by
 * itself when it ends (redeploy, crash, restart, network); off, the view freezes.
 */
export function Logs({ url }: { url: string }) {
  const [lines, setLines] = useState<LogLine[]>([])
  const [live, setLive] = useState(true)
  const [connected, setConnected] = useState(false)
  const box = useRef<HTMLPreElement>(null)
  const stick = useRef(true)
  // Where the view last scrolled itself: lines arriving before its scroll event must not unstick it.
  const autoTop = useRef(0)

  useEffect(() => {
    if (!live) return
    let source: EventSource | null = null
    let retry: ReturnType<typeof setTimeout> | undefined
    let stopped = false

    const connect = () => {
      // Each connection replays the last lines, so the view restarts from them instead of duplicating.
      source = new EventSource(`${url}?tail=300&lang=${lang()}`)
      let fresh = true
      source.onopen = () => setConnected(true)
      source.onmessage = (e) => {
        const line = JSON.parse(e.data) as LogLine & { end?: boolean }
        // The end of a stream may carry why (e.g. no container yet): show it, then reconnect.
        if (!line.end || line.text) {
          setLines((prev) => {
            const base = fresh ? [] : prev
            fresh = false
            return [...base.slice(-1999), { ...splitTime(line.text), stderr: line.stderr || line.end }]
          })
        }
        if (line.end) reconnect()
      }
      source.onerror = reconnect
    }
    const reconnect = () => {
      source?.close()
      setConnected(false)
      if (!stopped) retry = setTimeout(connect, RECONNECT_MS)
    }

    connect()
    return () => {
      stopped = true
      clearTimeout(retry)
      source?.close()
      setConnected(false)
    }
  }, [url, live])

  useEffect(() => {
    if (stick.current && box.current) {
      box.current.scrollTop = box.current.scrollHeight
      autoTop.current = box.current.scrollTop
    }
  }, [lines])

  return (
    <section className="logs-panel">
      <div className="logs-head">
        {live ? (
          <span className="live-status">
            <span className={`dot ${connected ? 'dot-up' : 'dot-warn'}`} />
            {connected ? t('En direct') : t('Reconnexion…')}
          </span>
        ) : (
          <span className="live-status">{t('En pause')}</span>
        )}
        <span className="spacer" />
        <button type="button" className="btn btn-ghost btn-small" disabled={lines.length === 0} onClick={() => setLines([])}>
          {t('Effacer')}
        </button>
        <label className="toggle">
          <input type="checkbox" checked={live} onChange={(e) => setLive(e.target.checked)} />
          {t('En direct')}
        </label>
      </div>
      <pre
        className="logs"
        ref={box}
        onScroll={(e) => {
          const el = e.currentTarget
          stick.current = el.scrollTop >= autoTop.current - 1 || el.scrollHeight - el.scrollTop - el.clientHeight < 40
        }}
      >
        {lines.length === 0 ? (
          <span className="log-muted">{t('Aucune ligne pour le moment.')}</span>
        ) : (
          lines.map((l, i) => (
            <span key={i} className={l.stderr ? 'log-err' : undefined}>
              {l.time && <span className="log-time">{l.time} </span>}
              {l.text}
              {'\n'}
            </span>
          ))
        )}
      </pre>
    </section>
  )
}

/** Where an app's logo comes from: Docker Hub, an uploaded picture, or its initial on a colour. */
export function LogoChooser({
  name,
  logo,
  autoPreview,
  autoText,
  save: saveLogo,
  onClose,
  onSaved,
}: {
  name: string
  logo: App['logo']
  autoPreview: ReactNode
  autoText: ReactNode
  save: (body: { mode: 'auto' | 'custom' | 'initial'; color?: string; image?: string }) => Promise<unknown>
  onClose: () => void
  onSaved: () => void
}) {
  const [mode, setMode] = useState(logo.mode)
  const [color, setColor] = useState(logo.color ?? '')
  const [picture, setPicture] = useState('') // a newly framed picture, as a data URL
  const [cropping, setCropping] = useState<File | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const file = useRef<HTMLInputElement>(null)
  const hasPicture = picture !== '' || (logo.mode === 'custom' && !!logo.url)

  async function save() {
    setBusy(true)
    setError('')
    try {
      await saveLogo({ mode, color: mode === 'initial' ? color : '', image: mode === 'custom' && picture ? picture : undefined })
      onSaved()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  const option = (value: App['logo']['mode'], preview: ReactNode, title: string, text: ReactNode, extra?: ReactNode) => (
    <label className={`logo-option ${mode === value ? 'selected' : ''}`}>
      <input type="radio" name="logo" checked={mode === value} onChange={() => (value === 'custom' && !hasPicture ? file.current?.click() : setMode(value))} />
      {preview}
      <span className="logo-option-text">
        <strong>{title}</strong>
        <small className="muted">{text}</small>
        {extra}
      </span>
    </label>
  )

  return (
    <>
      <Modal
        title={t('Logo de « {name} »', { name })}
        onClose={onClose}
        footer={
          <>
            <button type="button" className="btn" onClick={onClose} disabled={busy}>
              {t('Annuler')}
            </button>
            <button type="button" className="btn btn-primary" onClick={save} disabled={busy || (mode === 'custom' && !hasPicture)}>
              {t('Enregistrer')}
            </button>
          </>
        }
      >
        {option(
          'auto',
          autoPreview,
          t('Automatique'),
          autoText,
        )}
        {option(
          'custom',
          picture ? (
            <img className="app-logo app-logo-preview" src={picture} alt="" />
          ) : logo.mode === 'custom' && logo.url ? (
            <AppLogo url={logo.url} name={name} size={48} />
          ) : (
            <span className="app-logo app-logo-upload" aria-hidden="true">
              ↑
            </span>
          ),
          t('Mon image'),
          t('PNG, JPEG, WebP ou GIF, cadrée en carré.'),
          hasPicture && (
            <button type="button" className="link-btn" onClick={() => file.current?.click()}>
              {t('Choisir une autre image')}
            </button>
          ),
        )}
        {option(
          'initial',
          <AppLogo name={name} color={color || undefined} size={48} />,
          t('Initiale et couleur'),
          t('La première lettre du nom sur une couleur.'),
          <span className="color-swatches" role="radiogroup" aria-label={t('Couleur')}>
            {LOGO_COLORS.map((c) => (
              <button
                key={c}
                type="button"
                role="radio"
                aria-checked={color === c}
                aria-label={c}
                className={`swatch ${color === c ? 'on' : ''}`}
                style={{ background: c }}
                onClick={() => {
                  setColor(c)
                  setMode('initial')
                }}
              />
            ))}
          </span>,
        )}
        <input
          ref={file}
          type="file"
          accept="image/png,image/jpeg,image/webp,image/gif"
          hidden
          onChange={(e) => {
            const f = e.target.files?.[0]
            e.target.value = ''
            if (f) setCropping(f)
          }}
        />
        {error && <p className="error">{error}</p>}
      </Modal>
      {cropping && (
        <ImageCropper
          file={cropping}
          title={t('Cadrer le logo')}
          outWidth={256}
          outHeight={256}
          onCancel={() => setCropping(null)}
          onSave={async (dataUrl) => {
            setPicture(dataUrl)
            setMode('custom')
            setCropping(null)
          }}
        />
      )}
    </>
  )
}

/** Admins: move an app to another node, without a gap when it runs. */
function MoveApp({ app, onClose, onMoved }: { app: App; onClose: () => void; onMoved: () => void }) {
  const [choices, setChoices] = useState<NodeChoice[] | null>(null)
  const [nodeId, setNodeId] = useState(0)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api.nodeChoices().then((c) => {
      const others = c.filter((x) => x.id !== app.nodeId)
      setChoices(others)
      setNodeId(others[0]?.id ?? 0)
    }, (err) => setError(errorMessage(err)))
  }, [app.nodeId])

  // The data of an app's volumes stays on its node: a move needs saying so.
  const hasData = app.volumes.length > 0
  const [leaveData, setLeaveData] = useState(false)

  async function move() {
    setBusy(true)
    setError('')
    try {
      await api.moveApp(app.id, nodeId, leaveData)
      onMoved()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  return (
    <Modal
      title={t('Déplacer « {name} »', { name: app.name })}
      subtitle={t('Aujourd’hui sur {node}.', { node: app.nodeName })}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose} disabled={busy}>
            {t('Annuler')}
          </button>
          <button type="button" className="btn btn-primary" onClick={move} disabled={busy || !nodeId || (hasData && !leaveData)}>
            {t('Déplacer')}
          </button>
        </>
      }
    >
      {choices && choices.length === 0 ? (
        <p className="muted">{t('Aucun autre node en ligne.')}</p>
      ) : (
        <label className="field">
          <span>{t('Vers')}</span>
          <select value={nodeId} onChange={(e) => setNodeId(Number(e.target.value))}>
            {(choices ?? []).map((c) => (
              <option key={c.id} value={c.id}>
                {nodeChoiceLabel(c)}
              </option>
            ))}
          </select>
        </label>
      )}
      <p className="muted">
        {t('L’app démarre sur le nouveau node pendant que l’ancien continue de la servir ; l’ancien l’arrête dès qu’elle est en ligne. Si les deux nodes n’ont pas la même IP publique, son DNS change et l’ancien la garde encore quelques minutes. Les données écrites dans le conteneur ne suivent pas.')}
      </p>
      {hasData && (
        <label className="check-line warn-box">
          <input type="checkbox" checked={leaveData} onChange={(e) => setLeaveData(e.target.checked)} />
          <span>
            {t('L’app repart')} <strong>{t('sans ses données')}</strong> {t('sur le nouveau node : ses volumes ({paths}) restent sur {node}, où ils sont gardés jusqu’à la suppression de l’app.', { paths: app.volumes.map((v) => v.path).join(', '), node: app.nodeName })}
          </span>
        </label>
      )}
      {error && <p className="error">{error}</p>}
    </Modal>
  )
}

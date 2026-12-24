import { useEffect, useRef, useState } from 'react'
import { api, type Instance, type User } from './api'
import { Avatar, Logo, useRoute, useThemePreference } from './ui'
import { lang, setLang, t } from './i18n'
import Settings from './Settings'
import Nodes from './Nodes'
import VisibleNodes from './VisibleNodes'
import Apps from './Apps'
import Users from './Users'
import Profile from './Profile'
import Support from './Support'
import { MemberGrid, MemberPage } from './Members'

const roleLabels = (): Record<User['role'], string> => ({
  superadmin: t('superadmin'),
  admin: t('admin'),
  user: t('utilisateur'),
})

const DOCS_URL = 'https://github.com/thomas-bsn/forgeyard/tree/main/docs'

export default function Dashboard({
  instance,
  user,
  onLogout,
  onRefresh,
  githubStatus,
}: {
  instance: Instance
  user: User
  onLogout: () => void
  onRefresh: () => void
  githubStatus: string | null
}) {
  const admin = user.role === 'admin' || user.role === 'superadmin'
  const [route, go] = useRoute()
  const [pending, setPending] = useState(0)

  useEffect(() => {
    if (admin) api.requests().then((r) => setPending(r.length)).catch(() => {})
  }, [admin])

  // Support: admins see the requests awaiting an answer, members the answers they got.
  const [support, setSupport] = useState(0)
  useEffect(() => {
    // A superadmin also has the folder requests awaiting a decision.
    const load = () =>
      Promise.all([api.tickets(), user.role === 'superadmin' ? api.bindRequests(true) : Promise.resolve([])]).then(
        ([ts, binds]) => setSupport(ts.filter((t) => t.status === 'open' && (admin ? t.waiting && t.authorId !== user.id : !t.waiting)).length + binds.filter((r) => r.status === 'pending').length),
        () => {},
      )
    load()
    const t = setInterval(load, 60000)
    return () => clearInterval(t)
  }, [admin, user.id, route[0], route[1]])

  // The folder requests used to have a page of their own: old links land in the Support.
  useEffect(() => {
    if (route[0] !== 'bind-requests') return
    const id = Number(route[1] === 'review' ? route[2] : route[1])
    go(id ? `support/bind/${id}` : 'support')
  }, [route[0], route[1], route[2]])

  // A detail page names itself in the breadcrumb: its app, project or member rather than its id.
  const [crumb, setCrumb] = useState<{ key: string; name: string } | null>(null)
  useEffect(() => {
    const id = Number(route[1])
    if (!id) return
    const key = `${route[0]}/${route[1]}`
    const load =
      route[0] === 'apps' ? api.app(id).then((a) => a.name)
      : route[0] === 'projects' || route[0] === 'stacks' ? api.stack(id).then((p) => p.name)
      : route[0] === 'u' ? api.member(id).then((m) => m.displayName)
      : null
    load?.then((name) => setCrumb({ key, name }), () => {})
  }, [route[0], route[1]])
  const crumbName = route[0] === 'support' && route[1] === 'bind' ? t('Accès aux dossiers') : route[1] ? (crumb?.key === `${route[0]}/${route[1]}` ? crumb.name : /^\d+$/.test(route[1]) ? null : route[1]) : null

  async function logout() {
    await api.logout()
    onLogout()
  }

  // An app, a project or an external container opens under Apps, a member's profile under Members.
  const aliases: Record<string, string> = { containers: 'apps', projects: 'apps', stacks: 'apps', users: 'members', u: 'members' }
  const page = aliases[route[0]] ?? route[0] ?? 'apps'
  const pageLabels: Record<string, string> = { apps: t('Apps'), nodes: t('Nodes'), members: t('Membres'), support: t('Support'), settings: t('Réglages'), profile: t('Mon profil') }
  const tab = (value: string, label: string, count?: number) => (
    <a href={`#/${value}`} className={`chip ${page === value ? 'on' : ''}`} aria-current={page === value ? 'page' : undefined}>
      {label}
      {count ? <span className="count">{count}</span> : null}
    </a>
  )

  return (
    <div className="dashboard-shell">
      <header className="topbar">
        <a href="#/apps" className="brand-link">
          <Logo size={32} src={instance.iconUrl} />
          <span className="brand-name">{instance.name}</span>
        </a>
        <nav className="tabs" aria-label={t('Sections')}>
          {tab('apps', t('Apps'))}
          {tab('nodes', t('Nodes'))}
          {tab('members', t('Membres'), admin ? pending : 0)}
          {tab('support', t('Support'), support)}
        </nav>
        <span className="spacer" />
        <UserMenu user={user} admin={admin} pending={pending} onLogout={logout} />
      </header>

      <div className="dashboard-content">
        <div className="workspace-breadcrumb"><a href="#/apps">Forgeyard</a><span aria-hidden="true">›</span><a href={`#/${page}`}>{pageLabels[page] ?? t('Apps')}</a>{crumbName && <><span aria-hidden="true">›</span><span>{crumbName}</span></>}</div>
        {githubStatus && route.length < 2 && (
          <p className={`banner ${githubStatus === 'connected' ? 'banner-up' : 'banner-down'}`} role="status" style={{ marginBottom: 16 }}>
            {githubStatus === 'connected'
              ? t('Compte GitHub connecté : vous pouvez fermer cet onglet et revenir à votre app.')
              : githubStatus === 'expired'
                ? t('Ce lien de GitHub a expiré ou a déjà servi : recommencez.')
                : t('GitHub n’a pas abouti : recommencez, ou demandez à un admin de regarder les journaux du serveur.')}
          </p>
        )}
        {page === 'apps' && <Apps admin={admin} superadmin={user.role === 'superadmin'} userId={user.id} route={route.length ? route : ['apps']} go={go} />}
        {page === 'nodes' && (admin ? <Nodes localSupported={instance.localNodeSupported} /> : <VisibleNodes />)}
        {route[0] === 'u' && route[1] ? (
          <MemberPage id={Number(route[1])} me={user} />
        ) : (
          page === 'members' && (admin ? <Users me={user} onRequestsChange={setPending} /> : <MemberGrid />)
        )}
        {page === 'settings' && admin && <Settings superadmin={user.role === 'superadmin'} section={route[1]} onRenamed={onRefresh} />}
        {page === 'support' && <Support me={user} admin={admin} route={route} go={go} />}
        {page === 'profile' && <Profile user={user} section={route[1]} onChange={onRefresh} />}
      </div>
    </div>
  )
}

/** The signed-in user's picture, opening a menu: profile, instance settings, theme, docs, sign out. */
function UserMenu({ user, admin, pending, onLogout }: { user: User; admin: boolean; pending: number; onLogout: () => void }) {
  const [open, setOpen] = useState(false)
  const [theme, setTheme] = useThemePreference()
  const box = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    const onClick = (e: MouseEvent) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('mousedown', onClick)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onClick)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const close = () => setOpen(false)

  return (
    <div className="user-menu" ref={box}>
      <button type="button" className="user-button" aria-haspopup="menu" aria-expanded={open} aria-label={t('Menu du profil de {name}', { name: user.displayName })} onClick={() => setOpen(!open)}>
        <Avatar url={user.avatarUrl} name={user.displayName} size={36} />
        <span className="user-name">{user.displayName}</span>
        <svg className="user-chevron" width="14" height="14" viewBox="0 0 20 20" fill="none" aria-hidden="true"><path d="m5 7.5 5 5 5-5" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" /></svg>
        {pending > 0 && <span className="user-dot" aria-hidden="true" />}
      </button>
      {open && (
        <div className="menu" role="menu">
          <div className="menu-head">
            <Avatar url={user.avatarUrl} name={user.displayName} size={40} />
            <div>
              <strong>{user.displayName}</strong>
              <span className="muted">
                {roleLabels()[user.role]} · {user.method === 'discord' ? 'Discord' : t('identifiant')}
              </span>
            </div>
          </div>
          <a role="menuitem" href="#/profile" onClick={close}>
            {t('Mon profil')}
          </a>
          {admin && (
            <a role="menuitem" href="#/settings" onClick={close}>
              {t('Réglages de l’instance')}
            </a>
          )}
          <hr />
          <div className="menu-theme" role="group" aria-label={t('Apparence')}>
            <span className="menu-theme-label">{t('Apparence')}</span>
            <div className="menu-theme-options">
              {([
                ['system', t('Système')],
                ['light', t('Clair')],
                ['dark', t('Sombre')],
              ] as const).map(([value, label]) => (
                <button key={value} type="button" role="menuitemradio" aria-label={t('Apparence : {label}', { label })} title={label} aria-checked={theme === value} className={theme === value ? 'selected' : ''} onClick={() => { setTheme(value); close() }}>
                  <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    {value === 'system' ? (
                      <><rect x="3" y="4" width="18" height="13" rx="2" /><path d="M8 21h8M12 17v4" /></>
                    ) : value === 'light' ? (
                      <><circle cx="12" cy="12" r="4" /><path d="M12 2v2m0 16v2M4.93 4.93l1.42 1.42m11.3 11.3 1.42 1.42M2 12h2m16 0h2M4.93 19.07l1.42-1.42m11.3-11.3 1.42-1.42" /></>
                    ) : (
                      <path d="M20.8 14.2A8.8 8.8 0 0 1 9.8 3.2 8.8 8.8 0 1 0 20.8 14.2Z" />
                    )}
                  </svg>
                </button>
              ))}
            </div>
          </div>
          <div className="menu-theme" role="group" aria-label={t('Langue')}>
            <span className="menu-theme-label">{t('Langue')}</span>
            <div className="menu-theme-options">
              {([
                ['en', 'English'],
                ['fr', 'Français'],
              ] as const).map(([value, label]) => (
                <button key={value} type="button" role="menuitemradio" lang={value} aria-label={label} title={label} aria-checked={lang() === value} className={lang() === value ? 'selected' : ''} onClick={() => { close(); setLang(value) }}>
                  {value.toUpperCase()}
                </button>
              ))}
            </div>
          </div>
          <a role="menuitem" href={DOCS_URL} target="_blank" rel="noopener noreferrer" onClick={close}>
            {t('Documentation')}
          </a>
          <hr />
          <button type="button" role="menuitem" className="menu-danger" onClick={onLogout}>
            {t('Déconnexion')}
          </button>
        </div>
      )}
    </div>
  )
}

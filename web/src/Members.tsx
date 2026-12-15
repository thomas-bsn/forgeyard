import { useEffect, useState } from 'react'
import { api, errorMessage, type Member, type MemberApp, type MemberProfile, type MemberProject, type User } from './api'
import { stateLabels } from './Apps'
import { Banner } from './Profile'
import { kindLabels, ProjectLogo, projectStates } from './Projects'
import { AppLogo, Avatar, since } from './ui'
import { formatDate, t } from './i18n'

const roleLabels = (): Record<Member['role'], string> => ({ superadmin: t('superadmin'), admin: t('admin'), user: t('membre') })

/** How many apps and projects a member shows: "3 apps · 1 projet". */
function shownCounts(apps: number, projects: number): string {
  const a = apps > 1 ? t('{n} apps', { n: apps }) : t('{n} app', { n: apps })
  return projects === 0 ? a : `${a} · ${projects > 1 ? t('{n} projets', { n: projects }) : t('{n} projet', { n: projects })}`
}

/** A state with no colour of its own (arrêtée, terminée) gets a quiet grey dot rather than an empty one. */
function dot(tone: string): string {
  return `dot dot-${tone || 'idle'}`
}

/** Everyone signed up on the instance, to find people and open their profile. */
export function MemberGrid() {
  const [members, setMembers] = useState<Member[] | null>(null)
  const [query, setQuery] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    api.members().then(setMembers, (err) => setError(errorMessage(err)))
  }, [])

  const q = query.trim().toLowerCase()
  const shown = (members ?? []).filter((m) => !q || m.displayName.toLowerCase().includes(q) || m.bio.toLowerCase().includes(q))

  return (
    <div className="section">
      <div className="toolbar">
        <h1 className="toolbar-title">
          {t('Membres')} <span className="muted">{members?.length ?? 0}</span>
        </h1>
        <label className="search">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
            <circle cx="11" cy="11" r="7" />
            <path d="m20 20-3.5-3.5" />
          </svg>
          <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder={t('Nom, description…')} aria-label={t('Rechercher un membre')} />
        </label>
      </div>
      {error && <p className="error">{error}</p>}
      <div className="card-grid">
        {shown.map((m) => (
          <a key={m.id} href={`#/u/${m.id}`} className="member-card">
            <Avatar url={m.avatarUrl} name={m.displayName} size={48} />
            <span className="member-card-main">
              <strong>{m.displayName}</strong>
              <span className="muted">
                {roleLabels()[m.role]} · {shownCounts(m.publicApps, m.publicProjects)}
              </span>
              {m.bio && <span className="member-bio">{m.bio}</span>}
            </span>
          </a>
        ))}
      </div>
    </div>
  )
}

/** One line of a profile's app list: its logo, state, name and address (or what kind it is). */
function MemberAppRow({ app }: { app: MemberApp }) {
  const st = stateLabels[app.state]
  return (
    <div className="mini-list-row">
      <AppLogo url={app.logo.url} color={app.logo.color} name={app.name} size={32} />
      <span className={dot(st.tone)} title={st.label} />
      <strong>{app.service || app.name}</strong>
      {app.url ? (
        <a className="member-app-url" href={app.url} target="_blank" rel="noopener noreferrer">
          {app.url.replace(/^https?:\/\//, '')} ↗
        </a>
      ) : (
        <span className="muted member-app-url">{app.kind ? (kindLabels[app.kind] ?? app.kind) : t('pas d’adresse web')}</span>
      )}
    </div>
  )
}

/** A project on a profile: one line, opening the project with its apps. */
function MemberProjectRow({ project }: { project: MemberProject }) {
  const st = projectStates[project.state]
  const apps = project.services.length
  return (
    <a className="mini-list-row" href={`#/projects/${project.id}`}>
      <ProjectLogo project={project} size={32} />
      <span className={dot(st.tone)} title={st.label} />
      <strong>{project.name}</strong>
      <span className="member-project-label">
        {apps > 1 ? t('{n} apps', { n: apps }) : t('{n} app', { n: apps })} · {st.label}
      </span>
      <span className={project.url ? 'member-app-url' : 'muted member-app-url'}>
        {project.url ? `${project.url.replace(/^https?:\/\//, '')} ↗` : t('aucun service exposé')}
      </span>
      <span className="row-chevron" aria-hidden="true">
        ›
      </span>
    </a>
  )
}

const eventTones: Record<string, string> = { info: '', success: 'up', warning: 'warn', error: 'down' }

/** A member's public profile: who they are, the apps and projects they show, and how to reach them. */
export function MemberPage({ id, me }: { id: number; me: User }) {
  const [p, setP] = useState<MemberProfile | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    setP(null)
    api.member(id).then(setP, (err) => setError(errorMessage(err)))
  }, [id])

  if (error) return <div className="empty-state">{error}</div>
  if (!p) return null
  return <MemberProfileView p={p} me={me} />
}

/** The profile itself, apart from the fetch: who they are, what they show, how to reach them. */
function MemberProfileView({ p, me }: { p: MemberProfile; me: User }) {
  const self = p.id === me.id

  return (
    <div className="member-page">
      <section className="panel member-head">
        <Banner url={p.bannerUrl} color={p.accentColor} height={180} />
        <div className="member-head-body">
          <Avatar url={p.avatarUrl} name={p.displayName} size={104} />
          <div className="member-head-main">
            <h1>{p.displayName}</h1>
            <span className="muted">
              {roleLabels()[p.role]} · {t('membre depuis {date}', { date: formatDate(p.createdAt, { month: 'long', year: 'numeric' }) })}
            </span>
            {p.bio && <p className="member-bio-full">{p.bio}</p>}
          </div>
          <div className="row-actions">
            {self ? (
              <a className="btn" href="#/profile">
                {t('Modifier mon profil')}
              </a>
            ) : (
              <>
                {p.discordId && (
                  <a className="btn btn-discord" href={`https://discord.com/users/${p.discordId}`} target="_blank" rel="noopener noreferrer">
                    {t('Écrire sur Discord')}
                  </a>
                )}
                {p.email && (
                  <a className="btn" href={`mailto:${p.email}`}>
                    {t('Envoyer un email')}
                  </a>
                )}
              </>
            )}
          </div>
        </div>
      </section>

      <div className="member-columns">
        {!p.showApps ? (
          <section className="panel">
            <h2>{t('Apps et projets')}</h2>
            <p className="muted">
              {self ? t('Vous avez choisi de ne pas afficher vos apps ni vos projets.') : t('{name} n’affiche ni ses apps ni ses projets.', { name: p.displayName })}
            </p>
          </section>
        ) : (
          <>
            <section className="panel member-lists">
              <h2>
                {t('Apps')} <span className="section-count">{p.apps.length}</span>
              </h2>
              {p.apps.length === 0 ? (
                <p className="muted">{t('Aucune app seule : celles des projets sont listées dans leur projet.')}</p>
              ) : (
                <div className="mini-list">
                  {p.apps.map((a) => (
                    <MemberAppRow key={a.id} app={a} />
                  ))}
                </div>
              )}
              <h2>
                {t('Projets')} <span className="section-count">{p.projects.length}</span>
              </h2>
              {p.projects.length === 0 ? (
                <p className="muted">{t('Aucun projet.')}</p>
              ) : (
                <div className="mini-list">
                  {p.projects.map((proj) => (
                    <MemberProjectRow key={proj.id} project={proj} />
                  ))}
                </div>
              )}
            </section>
            <section className="panel">
              <h2>{t('Activité récente')}</h2>
              {p.activity.length === 0 ? (
                <p className="muted">{t('Rien pour le moment.')}</p>
              ) : (
                <ol className="timeline">
                  {p.activity.map((e, i) => (
                    <li key={i}>
                      <span className={dot(eventTones[e.kind])} />
                      <span className="timeline-when">{since(e.at)}</span>
                      <span className="timeline-what">
                        <b>{e.app}</b> · {e.message}
                      </span>
                    </li>
                  ))}
                </ol>
              )}
            </section>
          </>
        )}
      </div>
    </div>
  )
}

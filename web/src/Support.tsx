import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { api, errorMessage, type App, type BindRequest, type Ticket, type TicketDetail, type TicketKind, type User } from './api'
import { Avatar, Modal, since } from './ui'
import { formatDateTime, t } from './i18n'
import { BindRequestDetail, bindStatusLabels } from './BindRequests'

const POLL_MS = 15000

const kinds = (): { key: TicketKind; label: string; text: string; icon: ReactNode }[] => [
  {
    key: 'general',
    label: t('Général'),
    text: t('Une question, une idée'),
    icon: (
      <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12Z" />
      </svg>
    ),
  },
  {
    key: 'app',
    label: t('Une app'),
    text: t('Elle plante, ne répond pas…'),
    icon: (
      <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="3" y="3" width="7" height="7" rx="2" />
        <rect x="14" y="3" width="7" height="7" rx="2" />
        <rect x="3" y="14" width="7" height="7" rx="2" />
        <rect x="14" y="14" width="7" height="7" rx="2" />
      </svg>
    ),
  },
  {
    key: 'infra',
    label: t('Infra'),
    text: t('Un node, le réseau, le DNS'),
    icon: (
      <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="3" y="4" width="18" height="7" rx="2" />
        <rect x="3" y="13" width="18" height="7" rx="2" />
        <path d="M7 7.5h.01M7 16.5h.01" />
      </svg>
    ),
  },
]

const kindOf = (k: TicketKind) => kinds().find((x) => x.key === k)!

type Filter = 'open' | 'review' | 'closed' | 'all'

const folderIcon = (
  <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
  </svg>
)

/** What the list shows: a help ticket, or a request to mount folders of a node, both in the same list. */
type Entry = { key: string; href: string; title: string; sub: string; status: 'open' | 'closed'; review: boolean; flag: boolean; updatedAt: number; ticket?: Ticket }

const bindOpen = (r: BindRequest) => r.status === 'pending' || r.status === 'approving' || r.status === 'failed'

/** Help requests: members write to the admins, about anything, one of their apps or the infrastructure. */
export default function Support({ me, admin, route, go }: { me: User; admin: boolean; route: string[]; go: (path: string) => void }) {
  const [tickets, setTickets] = useState<Ticket[] | null>(null)
  const [filter, setFilter] = useState<Filter>('open')
  const [creating, setCreating] = useState(false)
  const [error, setError] = useState('')
  const [binds, setBinds] = useState<BindRequest[]>([])
  const superadmin = me.role === 'superadmin'
  const bindSelected = route[1] === 'bind' ? Number(route[2]) || 0 : 0
  const selected = route[1] === 'bind' ? 0 : Number(route[1]) || 0

  const load = () => {
    api.tickets().then(setTickets, (err) => setError(errorMessage(err)))
    api.bindRequests(superadmin).then(setBinds, () => {})
  }
  useEffect(() => {
    load()
    const t = setInterval(load, POLL_MS)
    return () => clearInterval(t)
  }, [])

  const entries: Entry[] = [
    ...(tickets ?? []).map((t): Entry => {
      const k = kindOf(t.kind)
      // Admins see what awaits an answer; members see what got one.
      const flag = t.status === 'open' && (admin ? t.waiting && t.authorId !== me.id : !t.waiting)
      return { key: `t${t.id}`, href: `#/support/${t.id}`, title: t.subject, sub: `${admin ? `${t.authorName} · ` : ''}${t.appName ? `${t.appName} · ` : k.label + ' · '}${since(t.updatedAt)}`, status: t.status, review: false, flag, updatedAt: t.updatedAt, ticket: t }
    }),
    ...binds.map((r): Entry => ({
      key: `b${r.id}`,
      href: `#/support/bind/${r.id}`,
      title: r.config.stack?.name ?? r.config.name ?? t('Accès à des dossiers'),
      sub: `${t('Accès aux dossiers')} · ${bindStatusLabels[r.status] ?? r.status} · ${superadmin ? `${r.authorName} · ` : ''}${since(r.createdAt)}`,
      status: bindOpen(r) ? 'open' : 'closed',
      review: superadmin && r.status === 'pending',
      flag: superadmin && r.status === 'pending',
      updatedAt: r.createdAt,
    })),
  ].sort((a, b) => b.updatedAt - a.updatedAt)
  const matches = (e: Entry, f: Filter) => (f === 'all' ? true : f === 'review' ? e.review : e.status === f)
  const shown = entries.filter((e) => matches(e, filter))
  const count = (f: Filter) => entries.filter((e) => matches(e, f)).length
  const filters: Filter[] = superadmin ? ['open', 'review', 'closed', 'all'] : ['open', 'closed', 'all']

  return (
    <div className="support">
      <aside className="panel support-list">
        <div className="support-list-head">
          <h1>{t('Support')}</h1>
          <button type="button" className="btn btn-primary btn-small" onClick={() => setCreating(true)}>
            + {t('Nouvelle demande')}
          </button>
        </div>
        <div className="segmented segmented-small" role="tablist" aria-label={t('Filtrer les demandes')}>
          {filters.map((f) => (
            <button key={f} type="button" role="tab" aria-selected={filter === f} className={filter === f ? 'on' : ''} onClick={() => setFilter(f)}>
              {{ open: t('Ouvertes'), review: t('À examiner'), closed: t('Fermées'), all: t('Toutes') }[f]} {count(f)}
            </button>
          ))}
        </div>
        {error && <p className="error">{error}</p>}
        {tickets && shown.length === 0 && (
          <p className="muted support-empty">{filter === 'open' ? t('Aucune demande en cours.') : t('Rien ici.')}</p>
        )}
        <nav className="ticket-list" aria-label={t('Demandes')}>
          {shown.map((e) => {
            const current = e.ticket ? e.ticket.id === selected : e.key === `b${bindSelected}`
            return (
              <a key={e.key} href={e.href} className={`ticket-item ${current ? 'on' : ''}`} aria-current={current ? 'page' : undefined}>
                <span className={`ticket-kind ${e.ticket ? `kind-${e.ticket.kind}` : 'kind-folder'}`} aria-hidden="true">
                  {e.ticket ? kindOf(e.ticket.kind).icon : folderIcon}
                </span>
                <span className="ticket-item-text">
                  <strong>{e.title}</strong>
                  <span className="muted">{e.sub}</span>
                </span>
                {e.flag && <span className="ticket-flag" title={e.ticket ? (admin ? t('À répondre') : t('Réponse reçue')) : t('À examiner')} />}
              </a>
            )
          })}
        </nav>
      </aside>

      <main className="support-main">
        {bindSelected ? (
          <BindRequestDetail key={bindSelected} id={bindSelected} superadmin={superadmin} onChange={load} />
        ) : selected ? (
          <Thread
            key={selected}
            id={selected}
            me={me}
            admin={admin}
            onChange={load}
          />
        ) : (
          <div className="empty-state support-welcome">
            <strong>{t('Besoin d’aide ?')}</strong>
            <span>
              {admin
                ? t('Écris aux admins de l’instance : une question, une app qui ne marche pas, un souci de node. Ils répondent ici.')
                : t('Écris aux admins de l’instance : une question, une app qui ne marche pas, un souci de node. Ils répondent ici, et sur ton webhook Discord si tu en as un (Mon profil › Notifications).')}
              {' '}{t('Les demandes d’accès à un dossier du node, faites en créant une app, se suivent ici aussi.')}
            </span>
            <button type="button" className="btn btn-primary" onClick={() => setCreating(true)}>
              {t('Nouvelle demande')}
            </button>
          </div>
        )}
      </main>

      {creating && (
        <NewTicket
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false)
            setFilter('open')
            load()
            go(`support/${t.id}`)
          }}
        />
      )}
    </div>
  )
}

function Thread({ id, me, admin, onChange }: { id: number; me: User; admin: boolean; onChange: () => void }) {
  const [ticket, setTicket] = useState<TicketDetail | null>(null)
  const [reply, setReply] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    const load = () => api.ticket(id).then(setTicket, (err) => setError(errorMessage(err)))
    load()
    const t = setInterval(load, POLL_MS)
    return () => clearInterval(t)
  }, [id])

  async function run(action: () => Promise<TicketDetail>) {
    setBusy(true)
    setError('')
    try {
      setTicket(await action())
      onChange()
      return true
    } catch (err) {
      setError(errorMessage(err))
      return false
    } finally {
      setBusy(false)
    }
  }

  async function send(e: FormEvent) {
    e.preventDefault()
    if (await run(() => api.replyTicket(id, reply))) setReply('')
  }

  if (!ticket) return error ? <p className="error">{error}</p> : <div className="empty-state">{t('Chargement…')}</div>
  const k = kindOf(ticket.kind)
  const closed = ticket.status === 'closed'

  return (
    <section className="panel thread">
      <header className="thread-head">
        <span className={`ticket-kind kind-${ticket.kind}`} aria-hidden="true">
          {k.icon}
        </span>
        <div className="header-title">
          <h2>{ticket.subject}</h2>
          <span className="muted">
            {k.label}
            {ticket.appName && (
              <>
                {' · '}
                {ticket.appId ? <a href={`#/apps/${ticket.appId}`}>{ticket.appName}</a> : ticket.appName}
              </>
            )}
            {admin && ` · ${t('par {name}', { name: ticket.authorName })}`} · {t('ouverte {since}', { since: since(ticket.createdAt) })}
          </span>
        </div>
        <span className={`badge ${closed ? '' : 'badge-accent'}`}>{closed ? t('Fermée') : t('Ouverte')}</span>
        <button type="button" className="btn btn-small" disabled={busy} onClick={() => run(() => api.setTicketStatus(id, closed ? 'open' : 'closed'))}>
          {closed ? t('Rouvrir') : t('Fermer')}
        </button>
      </header>

      <ol className="messages">
        {ticket.thread.map((m) => {
          const mine = m.authorId === me.id
          return (
            <li key={m.id} className={`message ${mine ? 'mine' : ''} ${m.staff ? 'staff' : ''}`}>
              <Avatar url={m.avatarUrl} name={m.authorName} size={32} />
              <div className="bubble">
                <span className="bubble-head">
                  <strong>{mine ? t('Toi') : m.authorName}</strong>
                  {m.staff && <span className="staff-tag">{t('admin')}</span>}
                  <span className="muted">{formatDateTime(m.createdAt, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })}</span>
                </span>
                <p>{m.body}</p>
              </div>
            </li>
          )
        })}
      </ol>

      <form className="reply" onSubmit={send}>
        <textarea
          value={reply}
          onChange={(e) => setReply(e.target.value)}
          placeholder={closed ? t('Écrire rouvre la demande…') : t('Ta réponse…')}
          rows={3}
          maxLength={5000}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) send(e)
          }}
        />
        <div className="reply-foot">
          {error ? <p className="error">{error}</p> : <span className="muted">{t('⌘/Ctrl + Entrée pour envoyer')}</span>}
          <button type="submit" className="btn btn-primary" disabled={busy || !reply.trim()}>
            {t('Envoyer')}
          </button>
        </div>
      </form>
    </section>
  )
}

function NewTicket({ onClose, onCreated }: { onClose: () => void; onCreated: (t: TicketDetail) => void }) {
  const [kind, setKind] = useState<TicketKind>('general')
  const [apps, setApps] = useState<App[]>([])
  const [appId, setAppId] = useState(0)
  const [subject, setSubject] = useState('')
  const [body, setBody] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api.apps().then((a) => {
      setApps(a)
      setAppId(a[0]?.id ?? 0)
    }, () => {})
  }, [])

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      onCreated(await api.createTicket({ kind, appId: kind === 'app' ? appId : undefined, subject, body }))
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  return (
    <Modal
      title={t('Nouvelle demande')}
      subtitle={t('Les admins de l’instance la reçoivent aussi sur Discord.')}
      onClose={onClose}
      onSubmit={submit}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose} disabled={busy}>
            {t('Annuler')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={busy || (kind === 'app' && !appId)}>
            {busy ? t('Envoi…') : t('Envoyer')}
          </button>
        </>
      }
    >
      <div className="source-pick source-pick-3" role="radiogroup" aria-label={t('À propos de')}>
        {kinds().map((k) => (
          <button key={k.key} type="button" role="radio" aria-checked={kind === k.key} className={`source-chip ${kind === k.key ? 'on' : ''}`} onClick={() => setKind(k.key)}>
            {k.icon}
            {k.label}
            <small className="muted">{k.text}</small>
          </button>
        ))}
      </div>
      {kind === 'app' &&
        (apps.length ? (
          <label className="field">
            <span>{t('App')}</span>
            <select value={appId} onChange={(e) => setAppId(Number(e.target.value))}>
              {apps.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name} · {a.nodeName}
                </option>
              ))}
            </select>
          </label>
        ) : (
          <p className="muted">{t('Tu n’as pas encore d’app : choisis « Général ».')}</p>
        ))}
      <label className="field">
        <span>{t('Sujet')}</span>
        <input value={subject} onChange={(e) => setSubject(e.target.value)} placeholder={t('Mon app répond 502')} minLength={3} maxLength={120} required autoFocus />
      </label>
      <label className="field">
        <span>{t('Message')}</span>
        <textarea value={body} onChange={(e) => setBody(e.target.value)} rows={6} maxLength={5000} placeholder={t('Ce que tu as fait, ce que tu vois, ce que tu attendais.')} required />
      </label>
      {error && <p className="error">{error}</p>}
    </Modal>
  )
}

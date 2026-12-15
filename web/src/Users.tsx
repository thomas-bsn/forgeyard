import { useEffect, useState } from 'react'
import { api, errorMessage, type Account, type AccountRequest, type App, type User } from './api'
import { Avatar, Modal } from './ui'
import { formatDate, formatDateTime, t } from './i18n'

const roleLabels = (): Record<Account['role'], string> => ({ superadmin: t('superadmin'), admin: t('admin'), user: t('utilisateur') })

/** Accounts and the requests waiting for an answer. */
export default function Users({ me, onRequestsChange }: { me: User; onRequestsChange: (n: number) => void }) {
  const [users, setUsers] = useState<Account[] | null>(null)
  const [requests, setRequests] = useState<AccountRequest[]>([])
  const [apps, setApps] = useState<App[]>([])
  const [managing, setManaging] = useState<number | null>(null)
  const [error, setError] = useState('')

  async function load() {
    try {
      const [u, r, a] = await Promise.all([api.users(), api.requests(), api.apps()])
      setUsers(u)
      setRequests(r)
      setApps(a)
      onRequestsChange(r.length)
      setError('')
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  useEffect(() => {
    load()
  }, [])

  const target = users?.find((u) => u.id === managing)

  return (
    <div className="section">
      <div className="toolbar">
        <h1 className="toolbar-title">
          {t('Membres')}{' '}
          <span className="muted">
            {(users?.length ?? 0) > 1 ? t('{n} comptes', { n: users?.length ?? 0 }) : t('{n} compte', { n: users?.length ?? 0 })}
          </span>
        </h1>
      </div>
      {error && <p className="error">{error}</p>}

      {requests.length > 0 && (
        <section className="panel requests-panel">
          <h2>
            {t('Demandes en attente')} <span className="text-warn">{requests.length}</span>
          </h2>
          {requests.map((r) => (
            <RequestRow key={r.id} request={r} onDone={load} />
          ))}
        </section>
      )}

      {users && (
        <div className="table-box">
          <table className="data-table">
            <thead>
              <tr>
                <th>{t('Compte')}</th>
                <th>{t('Connexion')}</th>
                <th>{t('Rôle')}</th>
                <th>{t('Apps')}</th>
                <th>{t('État')}</th>
                <th>
                  <span className="sr-only">{t('Actions')}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {users.map((u) => {
                const editable = u.role !== 'superadmin' && u.id !== me.id
                return (
                  <tr key={u.id}>
                    <td>
                      <span className="user-cell">
                        <Avatar url={u.avatarUrl} name={u.displayName} size={32} />
                        <a href={`#/u/${u.id}`} className="user-link">
                          <strong>{u.displayName}</strong>
                        </a>
                      </span>
                    </td>
                    <td>{u.method === 'discord' ? 'Discord' : t('Mot de passe')}</td>
                    <td>
                      <span className={`badge ${u.role === 'superadmin' ? 'badge-accent' : ''}`}>{roleLabels()[u.role]}</span>
                    </td>
                    <td>{u.appCount}</td>
                    <td>{u.disabled ? <span className="muted">{t('Désactivé')}</span> : u.appsSuspended ? <span className="text-warn">{t('Apps suspendues')}</span> : <span className="text-up">{t('Actif')}</span>}</td>
                    <td className="cell-actions">
                      {editable ? (
                        <button type="button" className="btn btn-small" onClick={() => setManaging(u.id)}>
                          {t('Gérer…')}
                        </button>
                      ) : (
                        <span className="muted">{u.id === me.id ? t('vous') : ''}</span>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      {target && (
        <ManageUser
          user={target}
          apps={apps.filter((a) => a.ownerId === target.id)}
          onClose={() => setManaging(null)}
          onChanged={load}
        />
      )}
    </div>
  )
}

function RequestRow({ request, onDone }: { request: AccountRequest; onDone: () => void }) {
  const [role, setRole] = useState<'user' | 'admin'>('user')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function run(action: () => Promise<unknown>) {
    setBusy(true)
    setError('')
    try {
      await action()
      onDone()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  return (
    <div className="request-row">
      <Avatar url={request.avatarUrl} name={request.displayName} size={32} />
      <div className="list-main">
        <strong>{request.displayName}</strong>
        <p className="muted">
          @{request.username}
          {request.email ? ` · ${request.email}` : ''} · {formatDateTime(request.createdAt)}
        </p>
        {error && <p className="error">{error}</p>}
      </div>
      <div className="row-actions">
        <select value={role} onChange={(e) => setRole(e.target.value as 'user' | 'admin')} aria-label={t('Rôle')} disabled={busy}>
          <option value="user">{t('Utilisateur')}</option>
          <option value="admin">{t('Admin')}</option>
        </select>
        <button type="button" className="btn btn-success" disabled={busy} onClick={() => run(() => api.acceptRequest(request.id, role))}>
          {t('Accepter')}
        </button>
        <button
          type="button"
          className="btn"
          disabled={busy}
          onClick={() => {
            const reason = window.prompt(t('Motif du refus (facultatif) :'))
            if (reason !== null) run(() => api.refuseRequest(request.id, reason))
          }}
        >
          {t('Refuser')}
        </button>
      </div>
    </div>
  )
}

function ManageUser({ user, apps, onClose, onChanged }: { user: Account; apps: App[]; onClose: () => void; onChanged: () => void }) {
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function run(action: () => Promise<unknown>, close = false) {
    setBusy(true)
    setError('')
    try {
      await action()
      onChanged()
      if (close) onClose()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      title={
        <span className="user-cell">
          <Avatar url={user.avatarUrl} name={user.displayName} size={36} />
          {user.displayName}
        </span>
      }
      subtitle={`${user.method === 'discord' ? 'Discord' : t('Identifiant et mot de passe')} · ${t('inscrit le {date}', { date: formatDate(user.createdAt) })}`}
      onClose={onClose}
      footer={
        <button type="button" className="btn btn-primary" onClick={onClose}>
          {t('Fermer')}
        </button>
      }
    >
      <label className="field">
        <span>{t('Rôle')}</span>
        <select value={user.role} disabled={busy} onChange={(e) => run(() => api.updateUser(user.id, { role: e.target.value as 'user' | 'admin' }))}>
          <option value="user">{t('Utilisateur : ses propres apps')}</option>
          <option value="admin">{t('Admin : toutes les apps, les nodes et les comptes')}</option>
        </select>
      </label>

      <div className="field">
        <span>{t('Ses apps')}</span>
        {apps.length === 0 ? (
          <p className="muted">{t('Aucune app.')}</p>
        ) : (
          <div className="mini-list">
            {apps.map((a) => (
              <a key={a.id} href={`#/apps/${a.id}`} className="mini-list-row" onClick={onClose}>
                <span className={`dot ${a.state === 'running' ? 'dot-up' : ['exited', 'restarting', 'error'].includes(a.state) ? 'dot-down' : ''}`} />
                <strong>{a.name}</strong>
                <span className="muted">
                  {a.nodeName} · {a.image}
                </span>
              </a>
            ))}
          </div>
        )}
      </div>

      <div className="danger-zone">
        <div className="danger-row">
          <div>
            <strong>{user.appsSuspended ? t('Apps suspendues') : t('Suspendre ses apps')}</strong>
            <small className="muted">
              {user.appsSuspended
                ? t('Ses apps restent arrêtées et ne peuvent pas être relancées. Réactiver ne les redémarre pas.')
                : t('Arrête toutes ses apps. Il peut encore se connecter mais pas les relancer.')}
            </small>
          </div>
          <button type="button" className="btn" disabled={busy} onClick={() => run(() => api.updateUser(user.id, { appsSuspended: !user.appsSuspended }))}>
            {user.appsSuspended ? t('Réactiver') : t('Suspendre')}
          </button>
        </div>
        <div className="danger-row">
          <div>
            <strong>{user.disabled ? t('Compte désactivé') : t('Désactiver le compte')}</strong>
            <small className="muted">{user.disabled ? t('Il ne peut plus se connecter.') : t('Le déconnecte et bloque ses connexions. Réversible.')}</small>
          </div>
          <button type="button" className="btn" disabled={busy} onClick={() => run(() => api.updateUser(user.id, { disabled: !user.disabled }))}>
            {user.disabled ? t('Réactiver') : t('Désactiver')}
          </button>
        </div>
        <div className="danger-row">
          <div>
            <strong className="text-down">{t('Supprimer le compte')}</strong>
            <small className="muted">{t('Supprime aussi ses apps, leurs conteneurs et leurs DNS.')}</small>
          </div>
          <button
            type="button"
            className="btn btn-danger"
            disabled={busy}
            onClick={() => {
              if (window.confirm(t('Supprimer le compte « {name} » et ses {n} app(s) ? C’est définitif.', { name: user.displayName, n: apps.length }))) {
                run(() => api.deleteUser(user.id), true)
              }
            }}
          >
            {t('Supprimer…')}
          </button>
        </div>
      </div>
      {error && <p className="error">{error}</p>}
    </Modal>
  )
}

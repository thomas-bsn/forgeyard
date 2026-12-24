import { useEffect, useState } from 'react'
import { api, errorMessage, type GithubAccount, type GithubRepo, type GithubSource } from './api'
import { t } from './i18n'

/** The repository, branch and paths an app is built from, among those the signed-in user can read. */
export default function GithubPick({ value, onChange }: { value: GithubSource; onChange: (v: GithubSource) => void }) {
  const [account, setAccount] = useState<GithubAccount | null>(null)
  const [repos, setRepos] = useState<GithubRepo[]>([])
  const [error, setError] = useState('')

  // GitHub opens in another tab: coming back to this one shows what changed there.
  useEffect(() => {
    let live = true
    const load = async () => {
      try {
        const a = await api.githubAccount()
        const list = a.login ? await api.githubRepos() : []
        if (!live) return
        setAccount(a)
        setRepos(list)
        setError('')
      } catch (err) {
        if (live) setError(errorMessage(err))
      }
    }
    load()
    window.addEventListener('focus', load)
    return () => {
      live = false
      window.removeEventListener('focus', load)
    }
  }, [])

  const key = (installation: number, repo: number) => `${installation}/${repo}`
  const current = value.repoId ? key(value.installationId, value.repoId) : ''
  // Someone who cannot read the app's repository still sees it, and edits the rest.
  const known = repos.some((r) => key(r.installationId, r.id) === current)
  const link = (href: string, label: string) => (
    <a href={href} target="_blank" rel="noopener noreferrer">
      {label}
    </a>
  )

  return (
    <>
      {account && !account.configured && <p className="error">{t('Un admin doit d’abord créer l’app GitHub de Forgeyard, dans Réglages › GitHub.')}</p>}
      {(account?.configured || value.repoId > 0) && (
        <label className="field">
          <span>{t('Dépôt')}</span>
          <select
            value={current}
            onChange={(e) => {
              const r = repos.find((x) => key(x.installationId, x.id) === e.target.value)
              if (r) onChange({ ...value, installationId: r.installationId, repoId: r.id, repo: r.fullName, branch: r.defaultBranch })
            }}
            required
          >
            <option value="" disabled>
              {t('Choisir un dépôt')}
            </option>
            {current && !known && <option value={current}>{value.repo}</option>}
            {repos.map((r) => (
              <option key={key(r.installationId, r.id)} value={key(r.installationId, r.id)}>
                {r.fullName}
                {r.private ? ` ${t('(privé)')}` : ''}
              </option>
            ))}
          </select>
          {account?.login ? (
            <small>
              {t('Compte GitHub : {login}.', { login: account.login })} {account.installUrl && link(account.installUrl, t('Ajouter des dépôts'))} · {link('/api/github/connect', t('changer de compte'))}
            </small>
          ) : (
            account?.configured && <small>{link('/api/github/connect', t('Connecter mon compte GitHub'))}</small>
          )}
        </label>
      )}
      {error && (
        <p className="error">
          {error} {link('/api/github/connect', t('Connecter mon compte GitHub'))}
        </p>
      )}
      {value.repoId > 0 && (
        <>
          <label className="field">
            <span>{t('Branche')}</span>
            <input className="mono" value={value.branch} onChange={(e) => onChange({ ...value, branch: e.target.value })} placeholder="main" required />
            <small>{t('Chaque push sur cette branche déploie son dernier commit.')}</small>
          </label>
          <label className="field">
            <span>{t('Dossier du code')}</span>
            <input className="mono" value={value.context} onChange={(e) => onChange({ ...value, context: e.target.value })} placeholder={t('tout le dépôt')} />
          </label>
          <label className="field">
            <span>{t('Chemin du Dockerfile')}</span>
            <input className="mono" value={value.dockerfile} onChange={(e) => onChange({ ...value, dockerfile: e.target.value })} placeholder={value.context ? `${value.context}/Dockerfile` : 'Dockerfile'} />
            <small>{t('Depuis la racine du dépôt. L’app est construite sur le node avec ce fichier.')}</small>
          </label>
        </>
      )}
    </>
  )
}

import { useEffect, useState, type FormEvent } from 'react'
import { api, errorMessage, type BackupSettings, type DiscordSettings, type GithubSettings, type NotifySettings, type Overcommit } from './api'
import { CopyField, DiscordAppSteps, Switch, WebhookForm, WebhookSteps } from './ui'
import DomainPanel from './Domain'
import { IconPicker } from './Cropper'
import { t } from './i18n'

function DiscordSettingsPanel() {
  const [settings, setSettings] = useState<DiscordSettings | null>(null)
  const [clientId, setClientId] = useState('')
  const [clientSecret, setClientSecret] = useState('')
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api
      .discordSettings()
      .then((s) => {
        setSettings(s)
        setClientId(s.clientId)
      })
      .catch((err) => setError(errorMessage(err)))
  }, [])

  async function save(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    setSaved(false)
    try {
      const s = await api.saveDiscordSettings(clientId, clientSecret)
      setSettings(s)
      setClientSecret('')
      setSaved(true)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (!settings) return error ? <p className="error">{error}</p> : null
  const enabled = settings.clientId !== '' && settings.hasSecret

  return (
    <form className="panel" onSubmit={save}>
      <div className="header">
        <h2 className="header-title">{t('Application Discord')}</h2>
        <span className={`banner ${enabled ? 'banner-up' : ''}`}>
          <span className={`dot ${enabled ? 'dot-up' : ''}`} />
          {enabled ? t('Activée') : t('Désactivée')}
        </span>
      </div>
      <DiscordAppSteps redirectUrl={settings.redirectUrl} />
      <label className="field">
        <span>Client ID</span>
        <input value={clientId} onChange={(e) => setClientId(e.target.value)} inputMode="numeric" placeholder="123456789012345678" />
        <small>{t('Laissez vide pour désactiver la connexion Discord.')}</small>
      </label>
      <label className="field">
        <span>Client Secret</span>
        <input
          type="password"
          value={clientSecret}
          onChange={(e) => setClientSecret(e.target.value)}
          placeholder={settings.hasSecret ? t('•••••••• (inchangé)') : ''}
          autoComplete="off"
        />
        <small>{t("Chiffré avant d'être enregistré, jamais réaffiché. Laissez vide pour garder l'actuel.")}</small>
      </label>
      {error && <p className="error">{error}</p>}
      <div className="panel-footer">
        {saved && <span className="muted">{t('Enregistré.')}</span>}
        <span className="spacer" />
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? t('Enregistrement…') : t('Enregistrer')}
        </button>
      </div>
    </form>
  )
}

/** The instance's GitHub App, created on GitHub in one click: its secrets come back to the server alone. */
function GithubPanel() {
  const [settings, setSettings] = useState<GithubSettings | null>(null)
  const [organization, setOrganization] = useState('')
  const [confirming, setConfirming] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const load = () => api.githubSettings().then(setSettings, (err) => setError(errorMessage(err)))
  useEffect(() => {
    load()
  }, [])

  async function create(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      const { url, manifest } = await api.githubManifest(organization)
      // GitHub takes the manifest from a form posted by the browser.
      const form = document.createElement('form')
      form.method = 'post'
      form.action = url
      const input = document.createElement('input')
      input.type = 'hidden'
      input.name = 'manifest'
      input.value = manifest
      form.append(input)
      document.body.append(form)
      form.submit()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  async function forget() {
    setBusy(true)
    setError('')
    try {
      await api.forgetGithubApp()
      setConfirming(false)
      await load()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (!settings) return error ? <p className="error">{error}</p> : null
  const reachable = settings.publicUrl.startsWith('https://')

  return (
    <form className="panel" onSubmit={create}>
      <div className="header">
        <h2 className="header-title">{t('Application GitHub')}</h2>
        <span className={`banner ${settings.configured ? 'banner-up' : ''}`}>
          <span className={`dot ${settings.configured ? 'dot-up' : ''}`} />
          {settings.configured ? t('Activée') : t('Désactivée')}
        </span>
      </div>
      {settings.configured ? (
        <>
          <p>
            <a href={settings.url} target="_blank" rel="noopener noreferrer">
              {settings.name}
            </a>
          </p>
          <p className="muted">{t('Chaque membre connecte son compte GitHub depuis Nouvelle app › GitHub, et installe l’app sur les dépôts qu’il veut déployer.')}</p>
          {confirming && <p>{t('Les apps déjà déployées continuent de tourner, mais les pushs ne les déploient plus et chacun devra reconnecter son compte. Supprimez aussi l’app sur GitHub.')}</p>}
        </>
      ) : (
        <>
          <ol className="steps-help">
            <li>{t('Cliquez sur « Créer l’app GitHub » : GitHub s’ouvre avec tout déjà rempli.')}</li>
            <li>{t('Sur GitHub, confirmez le nom proposé.')}</li>
            <li>{t('Vous revenez ici, l’app est prête : rien à copier.')}</li>
          </ol>
          {!reachable && <p className="error">{t('GitHub doit pouvoir joindre Forgeyard : donnez-lui d’abord une adresse publique en https dans Réglages › Général.')}</p>}
          <label className="field">
            <span>
              {t('Organisation GitHub')} <span className="muted">{t('(facultatif)')}</span>
            </span>
            <input value={organization} onChange={(e) => setOrganization(e.target.value)} placeholder="mon-equipe" />
            <small>{t('Vide : l’app appartient à votre compte GitHub. Les membres peuvent l’installer sur leurs dépôts dans les deux cas.')}</small>
          </label>
        </>
      )}
      {error && <p className="error">{error}</p>}
      <div className="panel-footer">
        <span className="spacer" />
        {!settings.configured ? (
          <button type="submit" className="btn btn-primary" disabled={busy || !reachable}>
            {t('Créer l’app GitHub')}
          </button>
        ) : confirming ? (
          <>
            <button type="button" className="btn" onClick={() => setConfirming(false)} disabled={busy}>
              {t('Annuler')}
            </button>
            <button type="button" className="btn btn-danger" onClick={forget} disabled={busy}>
              {t('Oublier l’app GitHub')}
            </button>
          </>
        ) : (
          <button type="button" className="btn" onClick={() => setConfirming(true)}>
            {t('Oublier l’app GitHub')}
          </button>
        )}
      </div>
    </form>
  )
}

/** The bot of the Discord application, which keeps the members' Discord pictures and names up to date. */
function DiscordBotPanel() {
  const [bot, setBot] = useState<{ set: boolean; name?: string } | null>(null)
  const [token, setToken] = useState('')
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api.discordBot().then(setBot, (err) => setError(errorMessage(err)))
  }, [])

  async function act(action: () => Promise<{ set: boolean; name?: string }>) {
    setBusy(true)
    setError('')
    setSaved(false)
    try {
      setBot(await action())
      setToken('')
      setSaved(true)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (!bot) return error ? <p className="error">{error}</p> : null
  return (
    <form
      className="panel"
      onSubmit={(e) => {
        e.preventDefault()
        act(() => api.saveDiscordBot(token))
      }}
    >
      <div className="header">
        <h2 className="header-title">
          {t('Bot')} <span className="muted">{t('(facultatif)')}</span>
        </h2>
        <span className={`banner ${bot.set ? 'banner-up' : ''}`}>
          <span className={`dot ${bot.set ? 'dot-up' : ''}`} />
          {bot.set ? (bot.name ? t('Actif : {name}', { name: bot.name }) : t('Actif')) : t('Pas de bot')}
        </span>
      </div>
      <p className="muted">
        {t('Sans bot, la photo, la bannière et le nom Discord d’un membre ne changent que quand il se reconnecte avec Discord. Avec, Forgeyard les relit chaque jour, et tout de suite quand une photo a changé.')}
      </p>
      <ol className="steps-help">
        <li>
          {t('Sur')}{' '}
          <a href="https://discord.com/developers/applications" target="_blank" rel="noopener noreferrer">
            discord.com/developers/applications
          </a>
          {t(', ouvrez la même application, onglet')} <b>Bot</b>.
        </li>
        <li>
          {t('Cliquez sur')} <b>Reset Token</b> {t('et collez le token ici. Le bot n’a besoin d’aucune permission ni d’être invité sur un serveur.')}
        </li>
      </ol>
      <label className="field">
        <span>{t('Token du bot')}</span>
        <input type="password" value={token} onChange={(e) => setToken(e.target.value)} placeholder={bot.set ? t('•••••••• (enregistré)') : ''} autoComplete="off" />
        <small>{t('Vérifié auprès de Discord, puis chiffré ; jamais réaffiché.')}</small>
      </label>
      {error && <p className="error">{error}</p>}
      <div className="panel-footer">
        {saved && <span className="muted">{bot.set ? t('Enregistré : les profils sont relus.') : t('Bot retiré.')}</span>}
        <span className="spacer" />
        {bot.set && (
          <button type="button" className="btn" disabled={busy} onClick={() => act(() => api.deleteDiscordBot())}>
            {t('Retirer')}
          </button>
        )}
        <button type="submit" className="btn btn-primary" disabled={busy || !token.trim()}>
          {busy ? t('Vérification…') : t('Enregistrer')}
        </button>
      </div>
    </form>
  )
}

type Section = 'general' | 'domain' | 'login' | 'discord' | 'github' | 'notifications' | 'backups' | 'capacity'

const sections = (): { id: Section; label: string; superadmin: boolean }[] => [
  { id: 'general', label: t('Général'), superadmin: true },
  { id: 'domain', label: t('Domaine des apps'), superadmin: true },
  { id: 'login', label: t('Connexion'), superadmin: true },
  { id: 'discord', label: 'Discord', superadmin: false },
  { id: 'github', label: 'GitHub', superadmin: false },
  { id: 'notifications', label: t('Notifications'), superadmin: false },
  { id: 'backups', label: t('Sauvegardes'), superadmin: false },
  { id: 'capacity', label: t('Capacité'), superadmin: false },
]

const intros = (): Record<Section, string> => ({
  general: t('Le nom de votre PaaS et l’adresse à laquelle on ouvre Forgeyard.'),
  domain: t('Chaque app reçoit une adresse sous ce domaine, et Forgeyard peut créer son DNS.'),
  login: t('Comment les comptes se connectent.'),
  discord: t('L’application Discord qui permet de se connecter avec Discord.'),
  github: t('L’app GitHub qui permet aux membres de déployer leurs dépôts, à chaque push.'),
  notifications: t('Les alertes envoyées aux admins dans un salon Discord.'),
  backups: t('Où vont les sauvegardes des volumes des projets docker-compose : un stockage compatible S3, hors des nodes, chiffré par restic.'),
  capacity: t('Ce que les apps peuvent réserver sur chaque node.'),
})

export default function Settings({ superadmin, section, onRenamed }: { superadmin: boolean; section?: string; onRenamed: () => void }) {
  const available = sections().filter((x) => superadmin || !x.superadmin)
  const current = available.find((x) => x.id === section) ?? available[0]

  return (
    <div className="settings">
      <nav className="settings-nav" aria-label={t('Réglages')}>
        {available.map((x) => (
          <a key={x.id} href={`#/settings/${x.id}`} aria-current={x.id === current.id ? 'page' : undefined}>
            {x.label}
          </a>
        ))}
      </nav>
      <div className="settings-main">
        <div>
          <h1>{current.label}</h1>
          <p className="muted">{intros()[current.id]}</p>
        </div>
        {current.id === 'general' && <GeneralPanel onRenamed={onRenamed} />}
        {current.id === 'domain' && <DomainPanel />}
        {current.id === 'login' && <LoginSettingsPanel />}
        {current.id === 'discord' && (
          <>
            <DiscordSettingsPanel />
            <DiscordBotPanel />
          </>
        )}
        {current.id === 'github' && <GithubPanel />}
        {current.id === 'notifications' && <NotifyPanel />}
        {current.id === 'backups' && <BackupsPanel />}
        {current.id === 'capacity' && <CapacityPanel />}
      </div>
    </div>
  )
}

const notifyKinds = (): { key: keyof NotifySettings['events']; title: string; text: string }[] => [
  { key: 'requests', title: t('Demandes de compte et de bind mounts'), text: t('Inscriptions Discord et suivi des demandes de bind mounts, dont l’approbation est réservée au superadmin.') },
  { key: 'support', title: t('Support'), text: t('Une demande d’aide, ou un nouveau message d’un membre sur la sienne.') },
  { key: 'crashes', title: t('Apps suspendues'), text: t('Une app plante 3 fois en 5 minutes : Forgeyard l’arrête.') },
  { key: 'nodes', title: t('Nodes hors ligne'), text: t('Un node ne répond plus depuis une minute, puis quand il revient.') },
  { key: 'backups', title: t('Sauvegardes en échec'), text: t('La sauvegarde planifiée d’un volume n’a pas abouti.') },
]

/** Admins: the Discord channel that receives the instance's alerts. */
function NotifyPanel() {
  const [settings, setSettings] = useState<NotifySettings | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    api.notifySettings().then(setSettings, (err) => setError(errorMessage(err)))
  }, [])

  if (!settings) return error ? <p className="error">{error}</p> : null

  async function setEvent(key: keyof NotifySettings['events'], value: boolean) {
    setError('')
    try {
      setSettings(await api.saveNotifySettings({ events: { ...settings!.events, [key]: value } }))
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <>
      <section className="panel">
        <h2>{t('Salon des admins')}</h2>
        <WebhookSteps />
        <WebhookForm
          isSet={settings.webhookSet}
          onSave={async (webhook) => setSettings(await api.saveNotifySettings({ webhook, events: settings.events }))}
          onTest={() => api.testNotify()}
          onClear={async () => setSettings(await api.saveNotifySettings({ clear: true, events: settings.events }))}
        />
      </section>
      <section className="panel">
        <h2>{t('Salon support')} <span className="muted">{t('(facultatif)')}</span></h2>
        <p className="muted">
          {t('Les demandes d’aide et de compte arrivent ici, à part des alertes. Sans ce salon, elles vont dans celui des admins.')}
        </p>
        <WebhookForm
          isSet={settings.supportWebhookSet}
          onSave={async (webhook) => setSettings(await api.saveNotifySettings({ supportWebhook: webhook, events: settings.events }))}
          onTest={() => api.testSupportNotify()}
          onClear={async () => setSettings(await api.saveNotifySettings({ clearSupport: true, events: settings.events }))}
        />
      </section>
      <section className="panel">
        <h2>{t('Ce qui est envoyé')}</h2>
        {notifyKinds().map((k) => (
          <div key={k.key} className="setting-row">
            <div className="header-title">
              <strong>{k.title}</strong>
              <p className="muted">{k.text}</p>
            </div>
            <Switch checked={settings.events[k.key]} onChange={(v) => setEvent(k.key, v)} label={k.title} />
          </div>
        ))}
        <p className="muted">{t('Chaque membre peut aussi recevoir les alertes de ses propres apps : Mon profil › Notifications.')}</p>
        {error && <p className="error">{error}</p>}
      </section>
    </>
  )
}

/** Admins: the S3-compatible storage the volumes' backups go to, and the password that encrypts them. */
function BackupsPanel() {
  const [settings, setSettings] = useState<BackupSettings | null>(null)
  const [form, setForm] = useState({ endpoint: '', bucket: '', prefix: 'forgeyard', region: '', accessKey: '', secretKey: '', password: '' })
  const [showPassword, setShowPassword] = useState(false)
  const [test, setTest] = useState<{ ok: boolean; error?: string; log?: string } | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  function loaded(s: BackupSettings) {
    setSettings(s)
    setForm({ endpoint: s.endpoint, bucket: s.bucket, prefix: s.prefix || (s.configured ? '' : 'forgeyard'), region: s.region, accessKey: s.accessKey, secretKey: '', password: s.password ?? '' })
  }
  useEffect(() => {
    api.backupSettings().then(loaded, (err) => setError(errorMessage(err)))
  }, [])

  async function save(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    setTest(null)
    try {
      loaded(await api.saveBackupSettings(form))
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  async function runTest() {
    setBusy(true)
    setTest(null)
    setError('')
    try {
      setTest(await api.testBackupSettings())
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (!settings) return error ? <p className="error">{error}</p> : null
  const field = (key: keyof typeof form, label: string, extra: { placeholder?: string; type?: string; required?: boolean; help?: string } = {}) => (
    <label className="field">
      <span>{label}</span>
      <input
        type={extra.type ?? 'text'}
        value={form[key]}
        onChange={(e) => setForm({ ...form, [key]: e.target.value })}
        placeholder={extra.placeholder}
        required={extra.required}
        autoComplete="off"
      />
      {extra.help && <small>{extra.help}</small>}
    </label>
  )
  return (
    <>
      <form className="panel" onSubmit={save}>
        <h2>{t('Stockage')}</h2>
        <p className="muted">
          {t('Un bucket chez un fournisseur compatible S3 (Scaleway, OVHcloud, Backblaze B2, AWS, Cloudflare R2, un MinIO ailleurs…). Les sauvegardes ne restent jamais sur les nodes : un disque qui lâche ne les emporte pas.')}
        </p>
        <div className="form-row">
          {field('endpoint', t('Adresse'), { placeholder: 'https://s3.fr-par.scw.cloud', required: true })}
          {field('region', t('Région'), { placeholder: t('fr-par (si demandée)') })}
        </div>
        <div className="form-row">
          {field('bucket', t('Bucket'), { placeholder: t('mes-sauvegardes'), required: true })}
          {field('prefix', t('Dossier'), { placeholder: 'forgeyard' })}
        </div>
        <div className="form-row">
          {field('accessKey', t('Clé d’accès'), { required: true })}
          {field('secretKey', t('Clé secrète'), { type: 'password', required: !settings.secretSet, placeholder: settings.secretSet ? t('enregistrée : laisser vide pour la garder') : '' })}
        </div>
        <label className="field">
          <span>{t('Mot de passe du dépôt')}</span>
          <span className="password-row">
            <input
              type={showPassword ? 'text' : 'password'}
              className="mono"
              value={form.password}
              onChange={(e) => setForm({ ...form, password: e.target.value })}
              placeholder={t('créé à l’enregistrement')}
              autoComplete="off"
            />
            <button type="button" className="btn btn-small" onClick={() => setShowPassword(!showPassword)}>
              {showPassword ? t('Masquer') : t('Afficher')}
            </button>
          </span>
          <small>
            {t('restic chiffre les sauvegardes avec ce mot de passe. Gardez-en une copie hors de Forgeyard : sans lui, elles sont illisibles. Le changer ne rend pas lisibles celles déjà faites avec l’ancien.')}
          </small>
        </label>
        {error && <p className="error">{error}</p>}
        <div className="panel-footer">
          <button type="submit" className="btn btn-primary" disabled={busy}>
            {t('Enregistrer')}
          </button>
          <button type="button" className="btn" disabled={busy || !settings.configured} onClick={runTest}>
            {t('Tester')}
          </button>
        </div>
        {test &&
          (test.ok ? (
            <p className="state-up">{t('Le dépôt répond : les sauvegardes peuvent y aller.')}</p>
          ) : (
            <div className="banner banner-down">
              <span className="dot dot-down" />
              <span>
                {test.error}
                {test.log && <pre className="mono test-log">{test.log}</pre>}
              </span>
            </div>
          ))}
      </form>
      <section className="panel">
        <h2>{t('Ce qui est sauvegardé')}</h2>
        <p className="muted">
          {t('Les volumes des projets et des apps, volume par volume, depuis leur page (onglet Volumes et sauvegardes) : tous les jours ou toutes les heures, en gardant les N dernières. Le volume d’une app postgres (image officielle) ou d’un service marqué')} <span className="mono">x-forgeyard: {'{ backup: { type: postgres } }'}</span>{' '}
          {t('est sauvegardé avec pg_dump, une copie cohérente de la base. Une restauration va toujours dans un volume neuf.')}
        </p>
      </section>
    </>
  )
}

/** Admins: how much of the nodes the apps can reserve. */
function CapacityPanel() {
  const [form, setForm] = useState<{ memory: string; cpu: string } | null>(null)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)

  const loaded = (o: Overcommit) => setForm({ memory: String(o.memoryPercent), cpu: String(o.cpuPercent) })
  useEffect(() => {
    api.capacitySettings().then(loaded, (err) => setError(errorMessage(err)))
  }, [])

  async function save(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    setSaved(false)
    try {
      loaded(await api.saveCapacitySettings({ memoryPercent: Number(form!.memory), cpuPercent: Number(form!.cpu) }))
      setSaved(true)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (!form) return error ? <p className="error">{error}</p> : null
  return (
    <form className="panel" onSubmit={save}>
      <h2>{t('Sur-engagement')}</h2>
      <p className="muted">
        {t('Chaque app réserve sa mémoire maximale sur son node, même arrêtée, et du CPU si elle en demande. À 100 %, les apps se partagent la machine moins 10 % gardés pour son système. Au-delà, on accepte plus d’apps que la machine ne peut en servir si toutes utilisent leur maximum en même temps : à court de mémoire, elle arrête des apps.')}
      </p>
      <div className="form-row">
        <label className="field">
          <span>{t('RAM (%)')}</span>
          <input type="number" min={100} max={1000} value={form.memory} onChange={(e) => setForm({ ...form, memory: e.target.value })} required />
        </label>
        <label className="field">
          <span>{t('CPU (%)')}</span>
          <input type="number" min={100} max={1000} value={form.cpu} onChange={(e) => setForm({ ...form, cpu: e.target.value })} required />
        </label>
      </div>
      <p className="muted">{t('Vérifié à la création, au déplacement et quand une app demande plus. Les apps déjà là continuent de tourner.')}</p>
      {error && <p className="error">{error}</p>}
      <div className="panel-footer">
        {saved && <span className="muted">{t('Enregistré.')}</span>}
        <span className="spacer" />
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? t('Enregistrement…') : t('Enregistrer')}
        </button>
      </div>
    </form>
  )
}

/** Superadmin only: the instance's name and Forgeyard's own address. */
function GeneralPanel({ onRenamed }: { onRenamed: () => void }) {
  const [loaded, setLoaded] = useState(false)
  const [name, setName] = useState('')
  const [publicUrl, setPublicUrl] = useState('')
  const [savedUrl, setSavedUrl] = useState('')
  const [redirect, setRedirect] = useState('')
  const [icon, setIcon] = useState<string | undefined>()
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    Promise.all([api.instance(), api.domainSettings()])
      .then(([i, d]) => {
        setName(i.name)
        setIcon(i.iconUrl)
        setPublicUrl(d.publicUrl)
        setSavedUrl(d.publicUrl)
        setRedirect(d.discordRedirectUrl)
        setLoaded(true)
      })
      .catch((err) => setError(errorMessage(err)))
  }, [])

  async function save(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const s = await api.saveGeneralSettings(name, publicUrl, 'sidebar')
      setName(s.name)
      setPublicUrl(s.publicUrl)
      if (s.publicUrl !== savedUrl) {
        setRedirect(s.publicUrl + '/api/auth/discord/callback')
        setNotice(t('Enregistré. L’adresse a changé : mettez à jour la redirection de votre application Discord (ci-dessous) et ouvrez désormais Forgeyard depuis la nouvelle adresse.'))
      } else {
        setNotice(t('Enregistré.'))
      }
      setSavedUrl(s.publicUrl)
      onRenamed()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (!loaded) return error ? <p className="error">{error}</p> : null
  return (
    <form className="panel" onSubmit={save}>
      <div className="field">
        <span>{t('Icône')}</span>
        <IconPicker
          current={icon}
          busy={busy}
          onPick={async (dataUrl) => {
            setError('')
            try {
              if (dataUrl) setIcon((await api.uploadIcon(dataUrl)).iconUrl)
              else {
                await api.deleteIcon()
                setIcon(undefined)
              }
              onRenamed()
            } catch (err) {
              setError(errorMessage(err))
            }
          }}
        />
      </div>
      <label className="field">
        <span>{t('Nom du PaaS')}</span>
        <input value={name} onChange={(e) => setName(e.target.value)} maxLength={64} required />
      </label>
      <label className="field">
        <span>{t('Adresse de Forgeyard')}</span>
        <input type="url" value={publicUrl} onChange={(e) => setPublicUrl(e.target.value)} placeholder={t('https://forgeyard.mondomaine.com')} required />
        <small>{t('Utilisée pour la connexion Discord, les commandes des nodes et le lien de secours.')}</small>
      </label>
      <div className="field"><span>{t('Affichage des apps')}</span><p className="muted">{t('Projets Compose détaillés, puis apps seules en tableau.')}</p></div>
      <div className="field">
        <span>{t('Redirection Discord')}</span>
        <CopyField value={redirect} />
        <small>{t('À déclarer à l’identique dans votre application Discord.')}</small>
      </div>
      {error && <p className="error">{error}</p>}
      {notice && <p className="muted">{notice}</p>}
      <div className="panel-footer">
        <span className="spacer" />
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? t('Enregistrement…') : t('Enregistrer')}
        </button>
      </div>
    </form>
  )
}

/** Superadmin only: whether people may sign in with a username and password. */
function LoginSettingsPanel() {
  const [enabled, setEnabled] = useState<boolean | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api
      .loginSettings()
      .then((s) => setEnabled(s.passwordLogin))
      .catch((err) => setError(errorMessage(err)))
  }, [])

  async function toggle(next: boolean) {
    setBusy(true)
    setError('')
    try {
      setEnabled((await api.saveLoginSettings(next)).passwordLogin)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (enabled === null) return error ? <p className="error">{error}</p> : null
  return (
    <div className="panel">
      <div className="setting-row">
        <div className="header-title">
          <h2>{t('Identifiant et mot de passe')}</h2>
          <p className="muted">
            {enabled
              ? t('Activé : on peut se connecter avec un identifiant et un mot de passe, en plus de Discord.')
              : t('Désactivé : tout le monde se connecte avec Discord.')}
          </p>
        </div>
        <Switch checked={enabled} onChange={toggle} disabled={busy} label={t('Connexion par identifiant et mot de passe')} />
      </div>
      {error && <p className="error">{error}</p>}
    </div>
  )
}

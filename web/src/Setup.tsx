import { useState, type FormEvent } from 'react'
import { api, ApiError, errorMessage, type DNSProviderKind, type DomainChoice, type IngressChoice, type Instance } from './api'
import { DiscordAppSteps, DiscordIcon, Logo, ProxySnippet, ThemeToggle } from './ui'
import { IconPicker } from './Cropper'
import { t } from './i18n'

const steps = () => [t('Token'), t('Instance'), t('Domaine'), t('Méthode'), t('Compte admin')]
const DOMAIN_STEP = 2
const CALLBACK_PATH = '/api/auth/discord/callback'
type Method = 'discord' | 'password'

export default function Setup({ instance, onDone }: { instance: Instance; onDone: () => void }) {
  const [step, setStep] = useState(0)
  const [token, setToken] = useState('')
  const [method, setMethod] = useState<Method>('discord')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [clientId, setClientId] = useState('')
  const [clientSecret, setClientSecret] = useState('')
  const [instanceName, setInstanceName] = useState('Forgeyard')
  const [icon, setIcon] = useState('') // a framed PNG data URL, sent with the setup
  const [publicUrl, setPublicUrl] = useState(window.location.origin)
  const [localNode, setLocalNode] = useState(instance.localNodeSupported)
  const [domain, setDomain] = useState<DomainChoice>({
    mode: 'provider',
    domain: '',
    publicIp: '',
    provider: instance.dnsProviders?.[0]?.name ?? 'cloudflare',
    credentials: {},
  })
  // When the local agent found ports 80/443 taken, another proxy already runs here: suggest putting apps behind it.
  const [webPorts, setWebPorts] = useState(instance.localWebPorts)
  const [localIp, setLocalIp] = useState(instance.localIp)
  const [ingress, setIngress] = useState<IngressChoice>({ mode: instance.localWebPorts === 'busy' ? 'proxy' : 'traefik', httpPort: 8090 })
  const cleanUrl = publicUrl.trim().replace(/\/+$/, '')
  const otherOrigin = cleanUrl !== window.location.origin
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const last = step === steps().length - 1

  function next(e: FormEvent) {
    e.preventDefault()
    setError('')
    if (step === 4 && method === 'password') {
      if (password.length < 12) return setError(t('Le mot de passe doit faire au moins 12 caractères.'))
      if (password !== confirm) return setError(t('Les mots de passe ne correspondent pas.'))
    }
    setStep(step + 1)
    // The local agent checks the ports while the wizard is open: ask again if it had not answered yet.
    if (step + 1 === DOMAIN_STEP && localNode && !webPorts) {
      api.instance().then((i) => {
        setWebPorts(i.localWebPorts)
        setLocalIp(i.localIp)
        if (i.localWebPorts === 'busy') setIngress((cur) => ({ ...cur, mode: 'proxy' }))
      }, () => {})
    }
  }

  async function finish(e: FormEvent) {
    e.preventDefault()
    setError('')
    setBusy(true)
    try {
      if (method === 'discord') {
        const { authorizeUrl } = await api.setupDiscord({ token, instanceName, publicUrl: cleanUrl, clientId, clientSecret, localNode, domain, ingress, icon: icon || undefined })
        // Discord sends the browser back to the server, which makes this account the superadmin.
        window.location.href = authorizeUrl
        return
      }
      await api.setup({ token, instanceName, publicUrl: cleanUrl, username, password, localNode, domain, ingress, icon: icon || undefined })
      onDone()
    } catch (err) {
      setError(errorMessage(err))
      // A wrong token is only detected at the end: go back to the step that needs fixing.
      if (err instanceof ApiError && err.status === 403) setStep(0)
      // Domain problems (wrong token, zone not found…) are fixed on the domain step.
      else if (err instanceof ApiError && err.status === 400 && /domain|IP|port|fournisseur|provider|zone|token|Cloudflare|OVH|Gandi|Porkbun/i.test(err.message)) setStep(DOMAIN_STEP)
      setBusy(false)
    }
  }

  return (
    <div className="auth-screen">
      <div className="auth-column wide">
        <div className="brand">
          <Logo size={34} src={icon || undefined} />
          {t('Bienvenue sur Forgeyard')}
        </div>

        <ol className="stepper">
          {steps().map((label, i) => (
            <li key={label} className={i === step ? 'current' : i < step ? 'done' : ''}>
              <span className="step-num">{i < step ? '✓' : i + 1}</span>
              {label}
            </li>
          ))}
        </ol>

        <form className="panel" onSubmit={last ? finish : next}>
          {step === 0 && (
            <>
              <h2>{t('Token de setup')}</h2>
              <p className="muted">
                {t("Pour prouver que vous êtes bien l'installateur, collez le token affiché dans les logs du serveur")} (
                <code>docker logs forgeyard</code>).
              </p>
              <label className="field">
                <span>Token</span>
                <input value={token} onChange={(e) => setToken(e.target.value)} required autoFocus />
              </label>
            </>
          )}

          {step === 1 && (
            <>
              <h2>{t('Votre instance')}</h2>
              <label className="field">
                <span>{t('Nom de votre PaaS')}</span>
                <input value={instanceName} onChange={(e) => setInstanceName(e.target.value)} maxLength={64} required autoFocus />
              </label>
              <div className="field">
                <span>{t('Icône (facultatif)')}</span>
                <IconPicker current={icon || undefined} onPick={setIcon} />
              </div>
              <label className="field">
                <span>{t('Adresse de Forgeyard')}</span>
                <input type="url" value={publicUrl} onChange={(e) => setPublicUrl(e.target.value)} placeholder={t('https://forgeyard.mondomaine.com')} required />
                <small>{t("L'adresse à laquelle vous et vos utilisateurs ouvrirez Forgeyard. Modifiable plus tard dans Réglages.")}</small>
              </label>
              {instance.localNodeSupported && (
                <label className="check">
                  <input type="checkbox" checked={localNode} onChange={(e) => setLocalNode(e.target.checked)} />
                  <span>
                    <b>{t('Faire tourner les apps sur cette machine')}</b>
                    <small>{t('Cette machine devient un node, sans rien à installer. D’autres machines pourront s’ajouter plus tard.')}</small>
                  </span>
                </label>
              )}
            </>
          )}

          {step === DOMAIN_STEP && (
            <DomainStep
              providers={instance.dnsProviders ?? []}
              domain={domain}
              onDomain={setDomain}
              localNode={localNode}
              webPorts={webPorts}
              localIp={localIp}
              ingress={ingress}
              onIngress={setIngress}
            />
          )}

          {step === 3 && (
            <>
              <h2>{t('Comment allez-vous vous connecter ?')}</h2>
              <p className="muted">{t("Ce compte sera le superadmin de l'instance. Il garde cette méthode de connexion.")}</p>
              <div className="auth-options">
                <button
                  type="button"
                  className={`auth-option ${method === 'discord' ? 'selected' : ''}`}
                  onClick={() => setMethod('discord')}
                  aria-pressed={method === 'discord'}
                >
                  <strong>Discord</strong>
                  <small>{t('Vous et vos utilisateurs vous connectez avec votre compte Discord.')}</small>
                </button>
                <button
                  type="button"
                  className={`auth-option ${method === 'password' ? 'selected' : ''}`}
                  onClick={() => setMethod('password')}
                  aria-pressed={method === 'password'}
                >
                  <strong>{t('Identifiant et mot de passe')}</strong>
                  <small>{t('Discord pourra être activé plus tard pour les autres utilisateurs.')}</small>
                </button>
              </div>
            </>
          )}

          {step === 4 && method === 'password' && (
            <>
              <h2>{t('Compte admin')}</h2>
              <label className="field">
                <span>{t('Identifiant')}</span>
                <input
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  pattern="[a-zA-Z0-9_\-]{3,32}"
                  title={t('3 à 32 caractères : lettres, chiffres, _ et -')}
                  autoComplete="username"
                  required
                  autoFocus
                />
              </label>
              <label className="field">
                <span>{t('Mot de passe')}</span>
                <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" required />
                <small>{t('12 caractères minimum.')}</small>
              </label>
              <label className="field">
                <span>{t('Confirmer le mot de passe')}</span>
                <input type="password" value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="new-password" required />
              </label>
            </>
          )}

          {step === 4 && method === 'discord' && (
            <>
              <h2>{t('Application Discord')}</h2>
              {otherOrigin && (
                <div className="banner banner-warn">
                  <span className="dot dot-warn" />
                  <span>
                    {t("Vous avez choisi l'adresse")} <b>{cleanUrl}</b> {t(': ouvrez ce wizard depuis cette adresse pour terminer avec Discord.')}
                  </span>
                </div>
              )}
              <DiscordAppSteps redirectUrl={cleanUrl + CALLBACK_PATH} />
              <label className="field">
                <span>Client ID</span>
                <input value={clientId} onChange={(e) => setClientId(e.target.value)} inputMode="numeric" placeholder="123456789012345678" required autoFocus />
              </label>
              <label className="field">
                <span>Client Secret</span>
                <input type="password" value={clientSecret} onChange={(e) => setClientSecret(e.target.value)} autoComplete="off" required />
                <small>{t("Il est chiffré avant d'être enregistré et ne sera plus jamais affiché.")}</small>
              </label>
            </>
          )}

          {last && method === 'discord' && (
            <p className="muted">{t('En terminant, vous serez envoyé sur Discord. Le compte avec lequel vous vous connectez deviendra le superadmin.')}</p>
          )}

          {error && <p className="error">{error}</p>}

          <div className="panel-footer">
            <ThemeToggle />
            <span className="spacer" />
            {step > 0 && (
              <button type="button" className="btn" onClick={() => setStep(step - 1)} disabled={busy}>
                {t('Retour')}
              </button>
            )}
            {last && method === 'discord' ? (
              <button type="submit" className="btn btn-discord" disabled={busy}>
                <DiscordIcon />
                {busy ? t('Redirection…') : t('Terminer avec Discord')}
              </button>
            ) : (
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {last ? (busy ? t('Installation…') : t('Terminer')) : t('Continuer')}
              </button>
            )}
          </div>
        </form>
      </div>
    </div>
  )
}

/** The wizard's domain step: the DNS provider's API token, and which reverse proxy serves the apps. */
function DomainStep({
  providers,
  domain,
  onDomain,
  localNode,
  webPorts,
  localIp,
  ingress,
  onIngress,
}: {
  providers: DNSProviderKind[]
  domain: DomainChoice
  onDomain: (d: DomainChoice) => void
  localNode: boolean
  webPorts?: 'busy' | 'free'
  localIp?: string
  ingress: IngressChoice
  onIngress: (i: IngressChoice) => void
}) {
  const kind = providers.find((p) => p.name === domain.provider)
  const set = (patch: Partial<DomainChoice>) => onDomain({ ...domain, ...patch })
  const host = domain.domain.trim().toLowerCase() || t('mondomaine.com')
  const typed = domain.mode === 'provider' ? domain.domain.trim().toLowerCase() : ''

  return (
    <>
      <h2>{t('Domaine de vos apps')}</h2>
      <p className="muted">{t('Chaque app aura son adresse, comme monapp.{host}. Forgeyard crée lui-même son DNS.', { host })}</p>
      <div className="auth-options">
        <button type="button" className={`auth-option ${domain.mode === 'provider' ? 'selected' : ''}`} onClick={() => set({ mode: 'provider' })} aria-pressed={domain.mode === 'provider'}>
          <strong>{t('Mon domaine')}</strong>
          <small>{t('Avec un token API de mon fournisseur DNS (recommandé).')}</small>
        </button>
        <button type="button" className={`auth-option ${domain.mode === 'none' ? 'selected' : ''}`} onClick={() => set({ mode: 'none' })} aria-pressed={domain.mode === 'none'}>
          <strong>{t('Plus tard')}</strong>
          <small>{t('Les apps seront joignables par IP et port.')}</small>
        </button>
      </div>

      {domain.mode === 'provider' && (
        <>
          <label className="field">
            <span>{t('Domaine')}</span>
            <input value={domain.domain} onChange={(e) => set({ domain: e.target.value })} placeholder={t('mondomaine.com')} required />
          </label>
          <label className="field">
            <span>{t('IP publique de ce serveur')}</span>
            <input value={domain.publicIp} onChange={(e) => set({ publicIp: e.target.value })} placeholder="203.0.113.10" required />
            <small>{t('Celle vers laquelle pointeront les domaines des apps.')}</small>
          </label>
          <label className="field">
            <span>{t('Fournisseur DNS')}</span>
            <select value={domain.provider} onChange={(e) => set({ provider: e.target.value, credentials: {} })}>
              {providers.map((p) => (
                <option key={p.name} value={p.name}>
                  {p.label}
                </option>
              ))}
            </select>
            <small>{t('Là où sont gérés les DNS du domaine, en général là où il a été acheté.')}</small>
          </label>
          {kind && (
            <>
              <p className="muted">
                {kind.help}{' '}
                <a href={kind.docsUrl} target="_blank" rel="noopener noreferrer">
                  {t('Ouvrir {name}', { name: kind.label })}
                </a>
              </p>
              {kind.fields.map((f) => (
                <label className="field" key={f.key}>
                  <span>{f.label}</span>
                  <input
                    type={f.secret ? 'password' : 'text'}
                    value={domain.credentials[f.key] ?? ''}
                    onChange={(e) => set({ credentials: { ...domain.credentials, [f.key]: e.target.value } })}
                    placeholder={f.placeholder}
                    autoComplete="off"
                    required
                  />
                </label>
              ))}
              <small className="muted">{t('Vérifié auprès de {name} à la fin du wizard, puis chiffré.', { name: kind.label })}</small>
            </>
          )}
        </>
      )}

      {localNode && (
        <>
          <h2>{t('Qui gère les ports 80 et 443 de cette machine ?')}</h2>
          {webPorts === 'busy' && (
            <p className="muted">{t('Un programme répond déjà sur ces ports (sûrement votre reverse proxy) : les apps passeront derrière lui.')}</p>
          )}
          {webPorts === 'free' && <p className="muted">{t('Ces ports sont libres : Forgeyard peut les prendre.')}</p>}
          <div className="auth-options">
            <button type="button" className={`auth-option ${ingress.mode === 'traefik' ? 'selected' : ''}`} onClick={() => onIngress({ ...ingress, mode: 'traefik' })} aria-pressed={ingress.mode === 'traefik'}>
              <strong>Forgeyard</strong>
              <small>{t('Il prend les ports 80 et 443 et gère le HTTPS. Rien à configurer.')}</small>
            </button>
            <button type="button" className={`auth-option ${ingress.mode === 'proxy' ? 'selected' : ''}`} onClick={() => onIngress({ ...ingress, mode: 'proxy' })} aria-pressed={ingress.mode === 'proxy'}>
              <strong>{t('Mon reverse proxy')}</strong>
              <small>{t('Caddy, Nginx… les garde, et envoie les apps à Forgeyard.')}</small>
            </button>
          </div>
          {ingress.mode === 'proxy' && (
            <>
              <label className="field">
                <span>{t('Port où Forgeyard reçoit les apps')}</span>
                <input type="number" min={1} max={65535} value={ingress.httpPort} onChange={(e) => onIngress({ ...ingress, httpPort: Number(e.target.value) })} required />
                <small>{t('Laissez 8090 sauf s’il est déjà pris.')}</small>
              </label>
              <ProxySnippet domain={typed} port={ingress.httpPort} detectedIp={localIp} />
            </>
          )}
        </>
      )}
    </>
  )
}

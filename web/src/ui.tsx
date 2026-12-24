import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { api, type Capacity } from './api'
import { formatBytes, formatDate, t } from './i18n'

/** The instance's icon when it has one, else Forgeyard's: a flame in a hexagon. */
export function Logo({ size = 32, src }: { size?: number; src?: string }) {
  if (src) {
    return <img className="instance-icon" src={src} alt="" width={size} height={size} style={{ borderRadius: size * 0.22 }} />
  }
  return (
    <svg width={size} height={size} viewBox="0 0 64 64" aria-hidden="true">
      <rect width="64" height="64" rx="14" fill="#0F1115" />
      <g transform="translate(10.88 10.88) scale(0.66)">
        <path d="M32 5L55 18.5V45.5L32 59L9 45.5V18.5Z" fill="none" stroke="#C9CED6" strokeWidth="4" strokeLinejoin="round" />
        <path d="M32 16C34 24 41 28 41 37C41 43 37 48 32 48C27 48 23 43 23 37C23 32 26 29 28 25C29 29 31 30 32 30C32 25 31 20 32 16Z" fill="#F26B1D" />
      </g>
    </svg>
  )
}

/** Shows the instance's icon in the browser tab, or Forgeyard's. */
export function setFavicon(src?: string) {
  const link = document.getElementById('favicon') as HTMLLinkElement | null
  if (link) {
    link.href = src || '/favicon.svg'
    link.type = src ? '' : 'image/svg+xml'
  }
}

export function DiscordIcon() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12z" />
    </svg>
  )
}

/** A value the user has to paste somewhere else, copied on click. */
export function CopyField({ value }: { value: string }) {
  const [copied, setCopied] = useState(false)
  return (
    <button
      type="button"
      className="copy"
      onClick={() => {
        navigator.clipboard?.writeText(value)
        setCopied(true)
        setTimeout(() => setCopied(false), 1500)
      }}
    >
      <code>{value}</code>
      <span className="muted">{copied ? t('Copié') : t('Copier')}</span>
    </button>
  )
}

export type ThemePreference = 'system' | 'light' | 'dark'

function readTheme(): ThemePreference {
  try {
    const saved = localStorage.getItem('theme')
    return saved === 'light' || saved === 'dark' ? saved : 'system'
  } catch {
    return 'system'
  }
}

function applyTheme(preference: ThemePreference) {
  if (preference === 'system') delete document.documentElement.dataset.theme
  else document.documentElement.dataset.theme = preference
}

export function applyStoredTheme() {
  applyTheme(readTheme())
}

/** The saved appearance choice. System mode leaves CSS in charge of following the OS preference. */
export function useThemePreference(): [ThemePreference, (preference: ThemePreference) => void] {
  const [preference, setPreference] = useState<ThemePreference>(readTheme)
  const select = (next: ThemePreference) => {
    applyTheme(next)
    try {
      if (next === 'system') localStorage.removeItem('theme')
      else localStorage.setItem('theme', next)
    } catch {
      // Private browsing: the choice just isn't remembered.
    }
    setPreference(next)
  }
  return [preference, select]
}

/** The resolved theme and a function switching to the other explicit appearance. */
export function useTheme(): ['light' | 'dark', () => void] {
  const [preference, select] = useThemePreference()
  const [, refreshSystemTheme] = useState(0)
  useEffect(() => {
    if (preference !== 'system') return
    const media = window.matchMedia('(prefers-color-scheme: dark)')
    const update = () => refreshSystemTheme((n) => n + 1)
    media.addEventListener('change', update)
    return () => media.removeEventListener('change', update)
  }, [preference])
  const current = preference === 'system' ? (window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light') : preference
  const toggle = () => {
    const next = current === 'dark' ? 'light' : 'dark'
    select(next)
  }
  return [current, toggle]
}

/** Toggles between light and dark, starting from the system preference. */
export function ThemeToggle() {
  const [current, toggle] = useTheme()
  const next = current === 'dark' ? 'light' : 'dark'
  return (
    <button
      type="button"
      className="icon-btn"
      aria-label={next === 'dark' ? t('Passer en thème sombre') : t('Passer en thème clair')}
      onClick={toggle}
    >
      {next === 'dark' ? (
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" />
        </svg>
      ) : (
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
          <circle cx="12" cy="12" r="4" />
          <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
        </svg>
      )}
    </button>
  )
}

/** How to register Forgeyard in a Discord application, shared by the setup wizard and the settings page. */
export function DiscordAppSteps({ redirectUrl }: { redirectUrl: string }) {
  return (
    <ol className="steps-help">
      <li>
        {t('Créez une application Discord sur')}{' '}
        <a href="https://discord.com/developers/applications" target="_blank" rel="noopener noreferrer">
          discord.com/developers/applications
        </a>
        .
      </li>
      <li>
        {t("Dans l'onglet")} <b>OAuth2</b>, {t('section')} <b>Redirects</b>, {t('ajoutez exactement cette adresse :')}
        <CopyField value={redirectUrl} />
        {t('Ouvrez toujours Forgeyard avec cette même adresse : Discord refuse les autres.')}
      </li>
      <li>
        {t('Toujours dans')} <b>OAuth2</b>, {t('copiez le')} <b>Client ID</b> {t('et le')} <b>Client Secret</b> {t('ici.')}
      </li>
    </ol>
  )
}

/** The local IP Forgeyard was opened with, when it was opened by IP. */
function guessLocalIp() {
  const host = window.location.hostname
  return /^\d{1,3}(\.\d{1,3}){3}$/.test(host) && host !== '127.0.0.1' ? host : ''
}

type ProxyKind = 'caddy' | 'nginx' | 'traefik' | 'npm' | 'haproxy' | 'apache'

function proxyExample(kind: ProxyKind, host: string, ip: string, port: number): string {
  const target = `${ip}:${port}`
  switch (kind) {
    case 'caddy':
      return `*.${host} {\n    reverse_proxy ${target}\n}`
    case 'nginx':
      return `server {\n    listen 443 ssl;\n    server_name *.${host};\n    # ssl_certificate ${t('et')} ssl_certificate_key : ${t('votre certificat wildcard')} *.${host}\n\n    location / {\n        proxy_pass http://${target};\n        proxy_set_header Host $host;\n        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n        proxy_set_header X-Forwarded-Proto $scheme;\n    }\n}`
    case 'traefik':
      return `# ${t('Configuration dynamique')} (file provider)\nhttp:\n  routers:\n    forgeyard-apps:\n      rule: "HostRegexp(\`^.+\\\\.${host.replace(/\./g, '\\\\.')}$\`)"\n      service: forgeyard-apps\n      tls:\n        certResolver: ${t('votre-resolver')}\n        domains:\n          - main: "${host}"\n            sans: ["*.${host}"]\n  services:\n    forgeyard-apps:\n      loadBalancer:\n        servers:\n          - url: "http://${target}"`
    case 'npm':
      return `Proxy Hosts › Add Proxy Host\n  Domain Names     *.${host}\n  Scheme           http\n  Forward Hostname ${ip}\n  Forward Port     ${port}\n  Websockets       ${t('activé')}\nSSL › ${t('certificat wildcard')} *.${host} (DNS Challenge)`
    case 'haproxy':
      return `frontend https\n    bind :443 ssl crt /etc/haproxy/certs/${host}.pem   # ${t('certificat wildcard')} *.${host}\n    http-request set-header X-Forwarded-Proto https\n    acl forgeyard_apps hdr_end(host) -i .${host}\n    use_backend forgeyard if forgeyard_apps\n\nbackend forgeyard\n    option forwardfor\n    server traefik ${target}`
    case 'apache':
      return `# a2enmod proxy proxy_http proxy_wstunnel rewrite ssl headers\n<VirtualHost *:443>\n    ServerName apps.${host}\n    ServerAlias *.${host}\n    SSLEngine on\n    # SSLCertificateFile / SSLCertificateKeyFile : ${t('votre certificat wildcard')} *.${host}\n\n    ProxyPreserveHost On\n    RequestHeader set X-Forwarded-Proto "https"\n    ProxyPass / http://${target}/ upgrade=websocket\n    ProxyPassReverse / http://${target}/\n</VirtualHost>`
  }
}

/**
 * What to add once to the user's own reverse proxy: every subdomain goes to Forgeyard's Traefik on this
 * machine, which then routes each app. The same rule works whether the proxy runs in Docker or not.
 */
export function ProxySnippet({ domain, port, detectedIp, initialIp }: { domain: string; port: number; detectedIp?: string; initialIp?: string }) {
  // detectedIp: found by the agent; initialIp: a sensible start, e.g. 127.0.0.1 for a proxy on the machine itself.
  const [ip, setIp] = useState(() => detectedIp || initialIp || guessLocalIp())
  const [editIp, setEditIp] = useState(false)
  useEffect(() => {
    if (detectedIp) setIp((cur) => cur || detectedIp)
  }, [detectedIp])
  const [kind, setKind] = useState<ProxyKind>('caddy')
  const shownIp = ip.trim() || t('IP_LOCALE')
  const host = domain || t('mondomaine.com')
  const kinds: [ProxyKind, string][] = [
    ['caddy', 'Caddy'],
    ['nginx', 'Nginx'],
    ['traefik', 'Traefik'],
    ['npm', 'Nginx Proxy Manager'],
    ['haproxy', 'HAProxy'],
    ['apache', 'Apache'],
  ]
  return (
    <>
      {detectedIp && !editIp ? (
        <div className="field">
          <span>{t('IP locale de cette machine')}</span>
          <div className="detected-ip">
            <code>{detectedIp}</code>
            <span className="muted">{t('trouvée par l’agent')}</span>
            <button type="button" className="link-btn" onClick={() => setEditIp(true)}>
              {t('utiliser une autre IP')}
            </button>
          </div>
          <small>{t('Si votre proxy joint cette machine par une autre adresse (autre carte réseau, VPN comme Tailscale…).')}</small>
        </div>
      ) : (
        <label className="field">
          <span>{t('IP locale de cette machine')}</span>
          <input value={ip} onChange={(e) => setIp(e.target.value)} placeholder="192.168.1.10" />
          <small>
            {t('Celle par laquelle votre proxy joint cette machine')} (<code>hostname -I</code>),{' '}
            {t('pas 127.0.0.1. Elle ne sert qu’à remplir l’exemple ci-dessous.')}
          </small>
        </label>
      )}
      <div className="proxy-rule">
        <strong>{t('Une seule règle à ajouter à votre reverse proxy')}</strong>
        <div className="proxy-rule-line">
          <code>*.{host}</code>
          <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M5 12h14M13 6l6 6-6 6" />
          </svg>
          <code>
            http://{shownIp}:{port}
          </code>
        </div>
        <small className="muted">
          {t('Tous les sous-domaines vers Forgeyard, avec un certificat wildcard. Ensuite chaque nouvelle app marche sans retoucher votre proxy.')}
        </small>
        <div className="segmented segmented-small" role="tablist" aria-label={t('Exemple pour')}>
          {kinds.map(([k, label]) => (
            <button key={k} type="button" role="tab" aria-selected={kind === k} className={kind === k ? 'on' : ''} onClick={() => setKind(k)}>
              {label}
            </button>
          ))}
        </div>
        <CopyField value={proxyExample(kind, host, shownIp, port)} />
        {kind === 'caddy' && (
          <details>
            <summary>{t('Caddy sans module DNS pour le wildcard ?')}</summary>
            <CopyField
              value={`{\n    on_demand_tls {\n        ask http://${shownIp}:8080/api/caddy/ask\n    }\n}\n\nhttps:// {\n    tls {\n        on_demand\n    }\n    reverse_proxy ${shownIp}:${port}\n}`}
            />
            <small className="muted">
              {t('Un certificat par app, créé à sa première visite, seulement si c’est une vraie app. Si votre Caddyfile a déjà un bloc')}{' '}
              <code>{'{ … }'}</code> {t('tout en haut, mettez')} <code>on_demand_tls</code> {t('dedans.')}
            </small>
          </details>
        )}
      </div>
    </>
  )
}

/**
 * A dialog over the page, closed with Escape, a click outside or the close button. With onSubmit, its
 * body and footer form one form, so Enter submits it.
 */
export function Modal({
  title,
  subtitle,
  onClose,
  onSubmit,
  footer,
  children,
  wide,
  aside,
}: {
  title: ReactNode
  subtitle?: ReactNode
  onClose: () => void
  onSubmit?: (e: FormEvent) => void
  footer?: ReactNode
  children: ReactNode
  wide?: boolean
  // aside: a column on the right of the body (a preview, the actions), below it on narrow screens.
  aside?: ReactNode
}) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = ref.current
    if (d && !d.open) d.showModal()
  }, [])
  const head = (
    <div className="modal-head">
      <div className="header-title">
        <h2>{title}</h2>
        {subtitle && <p className="muted">{subtitle}</p>}
      </div>
      <button type="button" className="icon-btn" aria-label={t('Fermer')} onClick={onClose}>
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
          <path d="M6 6l12 12M18 6 6 18" />
        </svg>
      </button>
    </div>
  )
  const body = <div className="modal-body">{children}</div>
  // With an aside, the title heads the left column and the aside runs the full height on the right.
  const content = aside ? (
    <div className="modal-split">
      <div className="modal-main">
        {head}
        {body}
      </div>
      <aside className="modal-aside">{aside}</aside>
    </div>
  ) : (
    <>
      {head}
      {body}
      {footer && <div className="modal-foot">{footer}</div>}
    </>
  )
  return (
    <dialog
      ref={ref}
      className={`modal ${wide ? 'modal-wide' : ''} ${aside ? 'modal-xl' : ''}`}
      onClose={onClose}
      onCancel={(e) => {
        e.preventDefault()
        onClose()
      }}
      onMouseDown={(e) => {
        if (e.target === ref.current) onClose()
      }}
    >
      {onSubmit ? <form onSubmit={onSubmit}>{content}</form> : content}
    </dialog>
  )
}

/** A person's picture: the one they uploaded or their Discord avatar, else their initial. */
export function Avatar({ url, name, size = 32 }: { url?: string; name: string; size?: number }) {
  const [broken, setBroken] = useState(false)
  useEffect(() => setBroken(false), [url])
  const style = { width: size, height: size, fontSize: size * 0.42 }
  if (url && !broken) {
    return <img className="avatar" src={url} alt="" style={style} onError={() => setBroken(true)} />
  }
  return (
    <span className="avatar avatar-initial" aria-hidden="true" style={style}>
      {name.trim().charAt(0).toUpperCase() || '?'}
    </span>
  )
}

let memberAvatars: Promise<Map<number, string>> | undefined

/** The pictures of the members, fetched once: an app only carries its owner's id and name. */
function loadMemberAvatars() {
  memberAvatars ??= api
    .members()
    .then((list) => new Map(list.map((m) => [m.id, m.avatarUrl ?? ''])))
    .catch(() => {
      memberAvatars = undefined
      return new Map<number, string>()
    })
  return memberAvatars
}

/** An owner's small picture and name; the name links to their profile unless `link` is false. */
export function OwnerChip({ id, name, link = true }: { id: number; name: string; link?: boolean }) {
  const [url, setUrl] = useState<string>()
  useEffect(() => {
    let live = true
    loadMemberAvatars().then((m) => live && setUrl(m.get(id)))
    return () => {
      live = false
    }
  }, [id])
  return (
    <span className="owner-chip">
      <Avatar url={url} name={name} size={18} />
      {link ? <a href={`#/u/${id}`}>{name}</a> : name}
    </span>
  )
}

/** Colours an app's initial is drawn on, picked from its name when none was chosen. */
const NAME_COLORS = ['#4f46e5', '#0891b2', '#16a34a', '#d97706', '#dc2626', '#9333ea', '#db2777', '#0d9488']

/** The colours to choose from: the automatic ones, and black (never picked from a name). */
export const LOGO_COLORS = [...NAME_COLORS, '#000000']

function nameColor(name: string): string {
  let h = 0
  for (const ch of name) h = (h * 31 + ch.charCodeAt(0)) >>> 0
  return NAME_COLORS[h % NAME_COLORS.length]
}

/** An app's logo: its image (from Docker Hub or uploaded), else its initial on a colour. */
export function AppLogo({ url, color, name, size = 40, faded }: { url?: string; color?: string; name: string; size?: number; faded?: boolean }) {
  const [broken, setBroken] = useState(false)
  useEffect(() => setBroken(false), [url])
  const style = { width: size, height: size, borderRadius: Math.round(size * 0.26), opacity: faded ? 0.5 : undefined }
  if (url && !broken) {
    return (
      <span className="app-logo app-logo-img" style={style} aria-hidden="true">
        <img src={url} alt="" onError={() => setBroken(true)} />
      </span>
    )
  }
  return (
    <span className="app-logo" style={{ ...style, background: color || nameColor(name), fontSize: size * 0.42 }} aria-hidden="true">
      {name.trim().charAt(0).toUpperCase() || '?'}
    </span>
  )
}

/** How long something has been up, as « depuis … » reads it: quelques secondes, 5 min, 2 h, 3 jours. */
export function upFor(unix: number): string {
  const s = Math.max(0, Date.now() / 1000 - unix)
  if (s < 60) return t('quelques secondes')
  if (s < 3600) return `${Math.floor(s / 60)} min`
  if (s < 48 * 3600) return `${Math.floor(s / 3600)} h`
  return t('{n} jours', { n: Math.floor(s / 86400) })
}

/** How to get a Discord webhook address, shared by instance and personal notifications. */
export function WebhookSteps() {
  return (
    <ol className="steps-help">
      <li>{t('Sur Discord, ouvrez les paramètres du salon qui recevra les alertes (un salon privé fait très bien l’affaire).')}</li>
      <li>
        <b>{t('Intégrations')}</b> › <b>Webhooks</b> › <b>{t('Nouveau webhook')}</b>, {t('puis')} <b>{t('Copier l’URL du webhook')}</b>.
      </li>
      <li>{t('Collez-la ici : elle est chiffrée et n’est plus jamais réaffichée.')}</li>
    </ol>
  )
}

/** An address field for a Discord webhook, with saving, a test message and removal. */
export function WebhookForm({
  isSet,
  onSave,
  onTest,
  onClear,
}: {
  isSet: boolean
  onSave: (webhook: string) => Promise<unknown>
  onTest: () => Promise<unknown>
  onClear: () => Promise<unknown>
}) {
  const [webhook, setWebhook] = useState('')
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function run(action: () => Promise<unknown>, done: string) {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await action()
      setNotice(done)
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="field">
      <span>{t('Webhook Discord')}</span>
      <div className="webhook-row">
        <input
          value={webhook}
          onChange={(e) => setWebhook(e.target.value)}
          placeholder={isSet ? t('•••••••• (enregistré)') : 'https://discord.com/api/webhooks/…'}
          autoComplete="off"
        />
        <button
          type="button"
          className="btn btn-primary"
          disabled={busy || !webhook.trim()}
          onClick={() =>
            run(async () => {
              await onSave(webhook.trim())
              setWebhook('')
            }, t('Webhook enregistré.'))
          }
        >
          {t('Enregistrer')}
        </button>
      </div>
      {isSet && (
        <span className="row-actions">
          <button type="button" className="btn btn-small" disabled={busy} onClick={() => run(onTest, t('Message de test envoyé : regardez votre salon Discord.'))}>
            {t('Envoyer un test')}
          </button>
          <button type="button" className="btn btn-small btn-danger" disabled={busy} onClick={() => run(onClear, t('Webhook retiré : plus aucune alerte.'))}>
            {t('Retirer')}
          </button>
        </span>
      )}
      {notice && <small className="text-up">{notice}</small>}
      {error && <p className="error">{error}</p>}
    </div>
  )
}

/** An on/off switch. */
export function Switch({ checked, onChange, label, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; disabled?: boolean }) {
  return (
    <button type="button" role="switch" aria-checked={checked} aria-label={label} className={`switch ${checked ? 'on' : ''}`} disabled={disabled} onClick={() => onChange(!checked)}>
      <span className="switch-knob" />
    </button>
  )
}

/**
 * A small area chart of values over time; max sets the top of the scale (else the highest value).
 * Hovering shows the moment and the value under the cursor.
 */
export function AreaChart({
  values,
  times,
  format,
  timeFormat,
  max,
  reference,
  color = 'var(--accent)',
  label,
}: {
  values: number[]
  times: number[]
  format: (v: number) => string
  timeFormat: (t: number) => string
  max?: number
  // reference: a level drawn as a dashed line (a capacity), shown once the curve comes within half of it.
  reference?: { value: number; label: string }
  color?: string
  label: string
}) {
  const [hover, setHover] = useState<number | null>(null)
  const W = 600
  const H = 120
  if (values.length < 2) {
    return <div className="chart-empty muted">{t('Pas encore assez de mesures : elles arrivent toutes les 15 s.')}</div>
  }
  const peakValue = Math.max(...values)
  const showRef = !!reference && peakValue >= reference.value / 2
  const top = Math.max(max ?? 0, ...values, showRef ? reference!.value * 1.08 : 0, 1e-9)
  const x = (i: number) => (i / (values.length - 1)) * W
  const y = (v: number) => H - (v / top) * (H - 4)
  const pts = values.map((v, i) => `${x(i).toFixed(1)},${y(v).toFixed(1)}`)
  const pick = (e: { clientX: number; currentTarget: HTMLElement }) => {
    const r = e.currentTarget.getBoundingClientRect()
    const i = Math.round(((e.clientX - r.left) / r.width) * (values.length - 1))
    setHover(Math.max(0, Math.min(values.length - 1, i)))
  }
  const pct = hover === null ? 0 : (hover / (values.length - 1)) * 100
  const peak = Math.max(...values)
  const avg = values.reduce((a, v) => a + v, 0) / values.length

  return (
    <div>
      <div className="chart-area" onMouseMove={pick} onMouseLeave={() => setHover(null)}>
        <svg className="chart" viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" role="img" aria-label={t('{label} : moyenne {avg}, pic {peak}', { label, avg: format(avg), peak: format(peak) })}>
          <line x1="0" y1={H / 2} x2={W} y2={H / 2} className="chart-grid" />
          {showRef && <line x1="0" y1={y(reference!.value)} x2={W} y2={y(reference!.value)} className="chart-ref" vectorEffect="non-scaling-stroke" />}
          <polygon points={`0,${H} ${pts.join(' ')} ${W},${H}`} fill={color} opacity="0.12" />
          <polyline points={pts.join(' ')} fill="none" stroke={color} strokeWidth="2" vectorEffect="non-scaling-stroke" />
        </svg>
        {showRef && (
          <span className="chart-ref-label" style={{ top: `${(y(reference!.value) / H) * 100}%` }}>
            {reference!.label}
          </span>
        )}
        {hover !== null && (
          <>
            <div className="chart-cursor" style={{ left: `${pct}%` }} />
            <div className="chart-point" style={{ left: `${pct}%`, top: `${(y(values[hover]) / H) * 100}%`, background: color }} />
            <div className={`chart-tip ${pct > 60 ? 'chart-tip-left' : ''}`} style={{ left: `${pct}%` }}>
              <strong>{format(values[hover])}</strong>
              <span>{timeFormat(times[hover])}</span>
            </div>
          </>
        )}
      </div>
      <div className="chart-legend muted">
        <span>
          {timeFormat(times[0])} → {timeFormat(times[times.length - 1])}
        </span>
        <span>
          {t('moyenne {avg} · pic {peak}', { avg: format(avg), peak: format(peak) })}
        </span>
      </div>
    </div>
  )
}

/** The page shown, from the address bar's hash (#/apps/3), so links and the back button work. */
export function useRoute(): [string[], (path: string) => void] {
  const read = () =>
    window.location.hash
      .replace(/^#\/?/, '')
      .split('/')
      .filter(Boolean)
  const [route, setRoute] = useState(read)
  useEffect(() => {
    const on = () => setRoute(read())
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  return [route, (path: string) => (window.location.hash = '/' + path)]
}

// Defined with the other locale-aware formats; kept exported from here for its callers.
export { formatBytes }

/** Whether a node can take these reservations: the server checks again, and decides. */
export function hasRoom(c: Capacity, memoryMb: number, cpu: number): boolean {
  return (
    (!c.memoryAllocatableBytes || c.memoryReservedBytes + memoryMb * 1024 * 1024 <= c.memoryAllocatableBytes) &&
    (!cpu || !c.cpuAllocatable || c.cpuReserved + cpu <= c.cpuAllocatable + 1e-9)
  )
}

/** What is left to reserve on a node, after its name in a list: nothing when unknown. */
export function roomLeft(c: Capacity): string {
  return c.memoryAllocatableBytes ? ` · ${t('{size} à réserver', { size: formatBytes(Math.max(0, c.memoryAllocatableBytes - c.memoryReservedBytes)) })}` : ''
}

export function since(unix?: number): string {
  if (!unix) return t('jamais')
  const min = Math.round((Date.now() / 1000 - unix) / 60)
  if (min < 1) return t("à l'instant")
  if (min < 60) return t('il y a {n} min', { n: min })
  if (min < 48 * 60) return t('il y a {n} h', { n: Math.round(min / 60) })
  return formatDate(unix)
}

/**
 * A redeploy answers at once, long before the new version runs: the button stays busy from the click until
 * the deployment has been seen (active) and is over, or for 15 s when it was too quick to be seen.
 */
export function useRedeploy(active: boolean): [busy: boolean, start: () => void] {
  const [pending, setPending] = useState(false)
  const seen = useRef(false)
  useEffect(() => {
    if (!pending) return
    if (active) {
      seen.current = true
      return
    }
    if (seen.current) {
      seen.current = false
      setPending(false)
      return
    }
    const timer = setTimeout(() => setPending(false), 15000)
    return () => clearTimeout(timer)
  }, [pending, active])
  return [pending || active, () => {
    seen.current = false
    setPending(true)
  }]
}

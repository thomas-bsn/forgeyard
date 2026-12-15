import en from './i18n/en/index.ts'

/**
 * The UI language. French is the source text: t() takes the French sentence and returns its English entry, or the
 * French itself when it has none. English is the default; the choice is kept in the browser, like the theme.
 */
export type Lang = 'en' | 'fr'

const KEY = 'lang'

function stored(): Lang {
  try {
    return localStorage.getItem(KEY) === 'fr' ? 'fr' : 'en'
  } catch {
    return 'en' // no localStorage (tests under Node, storage disabled)
  }
}

let current: Lang = stored()
let listener: ((l: Lang) => void) | null = null

export const lang = (): Lang => current

/** Saves the choice and lets the root re-render the app in it (see onLangChange). */
export function setLang(l: Lang) {
  current = l
  try {
    localStorage.setItem(KEY, l)
    document.documentElement.lang = l
  } catch {
    // Node tests: nothing to save or label
  }
  listener?.(l)
}

/** The root's way to remount the app when the language changes; one listener is enough. */
export function onLangChange(fn: (l: Lang) => void) {
  listener = fn
}

/** The French text in the current language, with its {name} placeholders filled. */
export function t(fr: string, vars?: Record<string, string | number>): string {
  const text = current === 'en' ? (en[fr] ?? fr) : fr
  return vars ? text.replace(/\{(\w+)\}/g, (m, k: string) => (k in vars ? String(vars[k]) : m)) : text
}

export const locale = () => (current === 'en' ? 'en-US' : 'fr-FR')

/** A unix time as a date, in the current language. */
export const formatDate = (unix: number, opts?: Intl.DateTimeFormatOptions) => new Date(unix * 1000).toLocaleDateString(locale(), opts)

/** A unix time as a date and time, in the current language. */
export const formatDateTime = (unix: number, opts?: Intl.DateTimeFormatOptions) => new Date(unix * 1000).toLocaleString(locale(), opts)

/** A unix time as a time of day, in the current language. */
export const formatTime = (unix: number, opts?: Intl.DateTimeFormatOptions) => new Date(unix * 1000).toLocaleTimeString(locale(), opts)

export const formatNumber = (n: number, opts?: Intl.NumberFormatOptions) => n.toLocaleString(locale(), opts)

/** Sizes in powers of 1024, as Docker counts memory limits (512 MB = 512 × 1024²). */
export function formatBytes(n: number): string {
  const k = 1024
  if (n >= k ** 4) return `${(n / k ** 4).toFixed(1)} ${t('To')}`
  if (n >= k ** 3) return `${(n / k ** 3).toFixed(1)} ${t('Go')}`
  if (n >= k ** 2) return `${Math.round(n / k ** 2)} ${t('Mo')}`
  return `${Math.round(n / k)} ${t('Ko')}`
}

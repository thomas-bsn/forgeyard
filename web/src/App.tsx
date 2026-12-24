import { useEffect, useState } from 'react'
import { api, ApiError, errorMessage, type Instance, type User } from './api'
import Setup from './Setup'
import Login from './Login'
import Dashboard from './Dashboard'
import { setFavicon } from './ui'
import { t } from './i18n'

type State =
  | { kind: 'loading' }
  | { kind: 'error'; message: string }
  | { kind: 'setup'; instance: Instance }
  | { kind: 'login'; instance: Instance }
  | { kind: 'ready'; instance: Instance; user: User }

/**
 * The result of a Discord sign-in (?discord=…) or of a recovery link (?link=…), passed back by the
 * server in the URL. It is read once and removed from the address bar.
 */
function takeAuthStatus(): string | null {
  const params = new URLSearchParams(window.location.search)
  const discord = params.get('discord')
  const link = params.get('link')
  if (!discord && !link) return null
  params.delete('discord')
  params.delete('link')
  const query = params.toString()
  window.history.replaceState(null, '', window.location.pathname + (query ? `?${query}` : ''))
  return discord ?? `link-${link}`
}

/** The result of a trip to GitHub (?github=…), read once like takeAuthStatus. */
function takeGithubStatus(): string | null {
  const url = new URL(window.location.href)
  const status = url.searchParams.get('github')
  if (!status) return null
  url.searchParams.delete('github')
  window.history.replaceState(null, '', url)
  return status
}

export default function App() {
  const [state, setState] = useState<State>({ kind: 'loading' })
  const [authStatus] = useState(takeAuthStatus)
  const [githubStatus] = useState(takeGithubStatus)

  async function load() {
    try {
      const instance = await api.instance()
      document.title = instance.name
      setFavicon(instance.iconUrl)
      if (instance.setupRequired) {
        setState({ kind: 'setup', instance })
        return
      }
      try {
        setState({ kind: 'ready', instance, user: await api.me() })
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) setState({ kind: 'login', instance })
        else throw err
      }
    } catch (err) {
      setState({ kind: 'error', message: errorMessage(err) })
    }
  }

  useEffect(() => {
    load()
  }, [])

  switch (state.kind) {
    case 'loading':
      return null
    case 'error':
      return (
        <div className="auth-screen">
          <div className="banner banner-down">
            <span className="dot dot-down" />
            {t('Impossible de joindre le serveur : {message}', { message: state.message })}
          </div>
        </div>
      )
    case 'setup':
      return <Setup instance={state.instance} onDone={load} />
    case 'login':
      return <Login instance={state.instance} authStatus={authStatus} onDone={load} />
    case 'ready':
      return <Dashboard githubStatus={githubStatus} instance={state.instance} user={state.user} onLogout={load} onRefresh={load} />
  }
}

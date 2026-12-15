import { StrictMode, useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import App from './App'
import { reloadOnStaleCode } from './staleCode'
import { applyStoredTheme } from './ui'
import { lang, onLangChange } from './i18n'
import './styles.css'

applyStoredTheme()
reloadOnStaleCode()
document.documentElement.lang = lang()

/** Remounts the app when the language changes, so every text is read again in the new one. */
function Root() {
  const [current, setCurrent] = useState(lang)
  useEffect(() => onLangChange(setCurrent), [])
  return <App key={current} />
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <Root />
  </StrictMode>,
)

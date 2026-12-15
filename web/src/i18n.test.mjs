import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import en from './i18n/en/index.ts'
import core from './i18n/en/core.ts'
import apps from './i18n/en/apps.ts'
import admin from './i18n/en/admin.ts'
import { t, setLang, formatBytes } from './i18n.ts'

const src = new URL('.', import.meta.url).pathname

/** Every web/src/**\/*.ts(x) file, tests aside. */
function sources(dir = src) {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
    e.isDirectory() ? sources(join(dir, e.name)) : /\.tsx?$/.test(e.name) ? [join(dir, e.name)] : [],
  )
}

// A literal t('…'), t("…") or t(`…`) call; template literals with ${…} are dynamic and cannot be checked.
const call = /\bt\(\s*(?:'((?:[^'\\\n]|\\.)*)'|"((?:[^"\\\n]|\\.)*)"|`((?:[^`\\$]|\\.)*)`)/g
const placeholders = (s) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort()

test('every French text passed to t() has its English translation', () => {
  const missing = []
  for (const file of sources()) {
    for (const m of readFileSync(file, 'utf8').matchAll(call)) {
      // The regex sees the source text: undo the escapes the way JavaScript reads the literal.
      const key = (m[1] ?? m[2] ?? m[3]).replace(/\\(.)/g, '$1')
      if (!(key in en)) missing.push(`${file.slice(src.length)}: ${key}`)
    }
  }
  assert.deepEqual(missing, [])
})

test('no English entry is empty and placeholders match their French key', () => {
  for (const [fr, english] of Object.entries(en)) {
    assert.ok(english.trim(), `empty translation for "${fr}"`)
    assert.deepEqual(placeholders(english), placeholders(fr), `placeholders differ for "${fr}"`)
  }
})

test('a key found in several dictionary files has the same English in each', () => {
  // index.ts spreads the files: a later one would silently override a different English.
  const files = { core, apps, admin }
  const differ = []
  for (const [name, dict] of Object.entries(files)) {
    for (const [fr, english] of Object.entries(dict)) {
      for (const [other, otherDict] of Object.entries(files)) {
        if (other > name && fr in otherDict && otherDict[fr] !== english) {
          differ.push(`${fr}: ${name} "${english}" / ${other} "${otherDict[fr]}"`)
        }
      }
    }
  }
  assert.deepEqual(differ, [])
})

test('t() translates into English and fills placeholders, French stays the source', () => {
  setLang('en')
  assert.equal(t('Déconnexion'), 'Sign out')
  assert.equal(t('Une phrase sans traduction'), 'Une phrase sans traduction')
  assert.equal(t('Menu du profil de {name}', { name: 'Ada' }), 'Profile menu of Ada')
  assert.equal(formatBytes(512 * 1024 ** 2), '512 MB')
  setLang('fr')
  assert.equal(t('Déconnexion'), 'Déconnexion')
  assert.equal(t('Menu du profil de {name}', { name: 'Ada' }), 'Menu du profil de Ada')
  assert.equal(formatBytes(1.5 * 1024 ** 3), '1.5 Go')
})

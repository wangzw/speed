import { useEffect, useRef } from 'react'
import { useAuthState } from '@speed/auth-core'
import {
  matchSupportedLanguage,
  readSupportedLanguages,
  SPEED_LOCALE_STORAGE_KEY,
  switchLanguage,
  useTranslation,
} from '@speed/i18n'

const LANGUAGE_PARAMETER = 'lang'

interface AppliedAccountLanguage {
  readonly key: string
  readonly replaced: string
}

function readStoredLanguage(): string | null {
  try {
    return window.localStorage.getItem(SPEED_LOCALE_STORAGE_KEY)
  } catch {
    return null
  }
}

function deviceNamesLanguage(supported: readonly string[]): boolean {
  const fromAddress = new URLSearchParams(window.location.search).get(
    LANGUAGE_PARAMETER,
  )
  if (
    fromAddress !== null &&
    matchSupportedLanguage(fromAddress, supported) !== null
  ) {
    return true
  }
  const stored = readStoredLanguage()
  return stored !== null && matchSupportedLanguage(stored, supported) !== null
}

/**
 * After sign-in it applies the account's stored language without persisting
 * it, unless the address or the device already names a supported language, and
 * none is applied while impersonating. When the session ends it restores the
 * language it replaced if the device still has no choice.
 */
export function ProfileLanguageSync(): null {
  const { i18n } = useTranslation()
  const snapshot = useAuthState()
  const applied = useRef<AppliedAccountLanguage | null>(null)

  useEffect(() => {
    const supported = readSupportedLanguages(i18n)
    if (snapshot.state !== 'authenticated' || snapshot.principal === null) {
      const previous = applied.current
      applied.current = null
      if (previous !== null && !deviceNamesLanguage(supported)) {
        void switchLanguage(i18n, previous.replaced, null)
      }
      return
    }
    if (snapshot.impersonating) {
      return
    }
    const matched = matchSupportedLanguage(snapshot.principal.locale, supported)
    if (matched === null || deviceNamesLanguage(supported)) {
      return
    }
    const key = `${snapshot.principal.account_id}\n${matched}`
    if (applied.current?.key === key || i18n.language === matched) {
      return
    }
    applied.current = {
      key,
      replaced: applied.current?.replaced ?? i18n.language,
    }
    void switchLanguage(i18n, matched, null)
  }, [i18n, snapshot])

  return null
}

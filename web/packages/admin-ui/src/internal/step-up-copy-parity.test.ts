import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const packagesDir = join(
  dirname(fileURLToPath(import.meta.url)),
  '..',
  '..',
  '..',
)

const LANGUAGES = ['zh-CN', 'en-US'] as const

type Language = (typeof LANGUAGES)[number]

const RESUME_PROMISE: Record<Language, string> = {
  'zh-CN': '回到原页面继续',
  'en-US': 'return to this page to continue',
}

interface StepUpCopy {
  readonly cannotElevateNoPassword?: string
  readonly cannotElevateUnsupported?: string
}

interface Bundle {
  readonly mfa?: { readonly stepUp?: StepUpCopy }
  readonly stepUp?: StepUpCopy
}

const CAUSES = ['cannotElevateNoPassword', 'cannotElevateUnsupported'] as const

function readBundle(packageName: string, language: Language): Bundle {
  return JSON.parse(
    readFileSync(
      join(packagesDir, packageName, 'src', 'locales', `${language}.json`),
      'utf8',
    ),
  ) as Bundle
}

function accountSentence(language: Language, cause: (typeof CAUSES)[number]): string {
  const sentence = readBundle('account-ui', language).mfa?.stepUp?.[cause]
  if (sentence === undefined) {
    throw new Error(`account-ui ${language} has no mfa.stepUp.${cause}`)
  }
  return sentence
}

function adminSentence(language: Language, cause: (typeof CAUSES)[number]): string {
  const sentence = readBundle('admin-ui', language).stepUp?.[cause]
  if (sentence === undefined) {
    throw new Error(`admin-ui ${language} has no stepUp.${cause}`)
  }
  return sentence
}

function causeClause(sentence: string): string {
  const match = /^[^。.]*[。.]/.exec(sentence)
  if (match === null) {
    throw new Error(`the sentence carries no first sentence: ${sentence}`)
  }
  return match[0]
}

describe('the shared unavailable explanation', () => {
  it.each(LANGUAGES)(
    'states the same causes in account-ui and admin-ui (%s)',
    (language) => {
      for (const cause of CAUSES) {
        expect(causeClause(accountSentence(language, cause))).toBe(
          causeClause(adminSentence(language, cause)),
        )
      }
    },
  )

  it.each(LANGUAGES)(
    'keeps the resume promise in account-ui alone (%s)',
    (language) => {
      for (const cause of CAUSES) {
        const clause = causeClause(adminSentence(language, cause))
        expect(accountSentence(language, cause).startsWith(clause)).toBe(true)
        expect(adminSentence(language, cause).startsWith(clause)).toBe(true)
        expect(accountSentence(language, cause)).toContain(
          RESUME_PROMISE[language],
        )
        expect(adminSentence(language, cause)).not.toContain(
          RESUME_PROMISE[language],
        )
      }
    },
  )
})

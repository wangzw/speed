/**
 * Runtime-scope enumeration and candidate selection for the restricted pager
 * import scan.
 */
import { readFileSync, readdirSync } from 'node:fs'
import { join, relative, sep } from 'node:path'

/** The ESLint rule that guards the pager import. */
export const RULE_ID = 'no-restricted-imports'

const SKIPPED_DIRECTORIES = new Set(['node_modules', 'dist', 'test-utils'])

function isRuntimeSource(relativePath) {
  if (!/\.(?:ts|tsx)$/.test(relativePath)) return false
  if (/\.(?:test|spec)\.(?:ts|tsx)$/.test(relativePath)) return false
  return !relativePath.split('/').includes('test-utils')
}

function collectFiles(directory, baseDirectory, matches, found) {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const fullPath = join(directory, entry.name)
    if (entry.isDirectory()) {
      if (SKIPPED_DIRECTORIES.has(entry.name)) continue
      collectFiles(fullPath, baseDirectory, matches, found)
    } else if (entry.isFile()) {
      const relativePath = relative(baseDirectory, fullPath).split(sep).join('/')
      if (isRuntimeSource(relativePath) && matches(relativePath)) {
        found.push(fullPath)
      }
    }
  }
}

/**
 * Enumerates the web packages' runtime TS and TSX sources under each package's
 * `src/` directory, excluding tests, specs and `test-utils/`.
 *
 * @param {string} webRoot Absolute path of the web workspace.
 * @returns {string[]} Absolute paths of the runtime source files, sorted.
 */
export function webRuntimeFiles(webRoot) {
  const found = []
  const matches = (relativePath) =>
    /^packages\/[^/]+\/src\/.+\.(?:ts|tsx)$/.test(relativePath)
  collectFiles(join(webRoot, 'packages'), webRoot, matches, found)
  return found.sort()
}

/**
 * Enumerates the demo host's runtime TS and TSX sources under `src/`,
 * excluding tests, specs and `test-utils/`.
 *
 * @param {string} demoWebRoot Absolute path of the demo web host.
 * @returns {string[]} Absolute paths of the runtime source files, sorted.
 */
export function demoRuntimeFiles(demoWebRoot) {
  const found = []
  const matches = (relativePath) => /^src\/.+\.(?:ts|tsx)$/.test(relativePath)
  collectFiles(join(demoWebRoot, 'src'), demoWebRoot, matches, found)
  return found.sort()
}

function literalGlobPrefix(glob) {
  const special = new Set(['*', '?', '[', ']', '{', '}', '(', ')', '!', '\\'])
  let end = glob.length
  for (let index = 0; index < glob.length; index += 1) {
    if (special.has(glob[index])) {
      end = index
      break
    }
  }
  let prefix = glob.slice(0, end)
  while (prefix.endsWith('/')) {
    prefix = prefix.slice(0, -1)
  }
  return prefix
}

/**
 * @typedef {object} RestrictedToken
 * @property {string} text Literal module name or literal pattern prefix.
 * @property {string[] | null} importNames Restricted names when the entry
 *   restricts only named imports; `null` when any import of the module is
 *   restricted.
 */

/** Reads the `importNames` field of a path or pattern entry. */
function readImportNames(entry) {
  if (entry.importNames === undefined) return { ok: true, importNames: null }
  if (
    !Array.isArray(entry.importNames)
    || entry.importNames.some((name) => typeof name !== 'string' || name === '')
  ) {
    return { ok: false }
  }
  return { ok: true, importNames: [...entry.importNames] }
}

/**
 * Extracts conservative text tokens from resolved `no-restricted-imports`
 * options: every restricted path name and the literal prefix of every pattern
 * group. An entry with `importNames` keeps its restricted names so the
 * prefilter can require one of them alongside the module name. A `null` result
 * means a restriction cannot be narrowed textually and every file must be
 * treated as a candidate.
 *
 * @param {unknown[]} options Resolved rule options, after the severity.
 * @returns {RestrictedToken[] | null} Text tokens to look for in source files.
 */
export function restrictedModuleTokens(options) {
  /** @type {Map<string, string[] | null>} */
  const tokens = new Map()
  const addToken = (text, importNames) => {
    if (!tokens.has(text)) {
      tokens.set(text, importNames)
      return
    }
    const existing = tokens.get(text)
    if (existing === null || importNames === null) {
      tokens.set(text, null)
      return
    }
    tokens.set(text, [...new Set([...existing, ...importNames])])
  }
  for (const entry of options) {
    if (entry === undefined || entry === null) continue
    if (typeof entry !== 'object' || Array.isArray(entry)) return null
    if (entry.paths !== undefined) {
      if (!Array.isArray(entry.paths)) return null
      for (const restrictedPath of entry.paths) {
        if (
          typeof restrictedPath !== 'object'
          || restrictedPath === null
          || typeof restrictedPath.name !== 'string'
          || restrictedPath.name === ''
        ) {
          return null
        }
        const parsed = readImportNames(restrictedPath)
        if (!parsed.ok) return null
        addToken(restrictedPath.name, parsed.importNames)
      }
    }
    if (entry.patterns !== undefined) {
      if (!Array.isArray(entry.patterns)) return null
      for (const pattern of entry.patterns) {
        if (typeof pattern !== 'object' || pattern === null) return null
        if ('regex' in pattern || 'importNamePattern' in pattern) return null
        const parsed = readImportNames(pattern)
        if (!parsed.ok) return null
        const group = Array.isArray(pattern.group)
          ? pattern.group
          : [pattern.group]
        if (group.length === 0) return null
        for (const glob of group) {
          if (typeof glob !== 'string' || glob === '') return null
          const prefix = literalGlobPrefix(glob)
          if (prefix === '') return null
          addToken(prefix, parsed.importNames)
        }
      }
    }
  }
  return [...tokens].map(([text, importNames]) => ({ text, importNames }))
}

/**
 * Reads the tokens of the guarded rule from the configuration ESLint resolves
 * for a file path.
 *
 * @param {import('eslint').ESLint} eslint Configured ESLint instance.
 * @param {string} filePath A file path under the instance's cwd.
 * @returns {Promise<RestrictedToken[] | null>} Text tokens, or `null` to keep every file.
 */
export async function loadRestrictedModuleTokens(eslint, filePath) {
  const config = await eslint.calculateConfigForFile(filePath)
  const rule = config.rules?.[RULE_ID]
  if (!Array.isArray(rule)) return []
  const severity = rule[0]
  if (severity === 0 || severity === 'off') return []
  return restrictedModuleTokens(rule.slice(1))
}

/**
 * Reports whether lowered text holds `*...as` or `export...*` before a `from`:
 * `*` within 64 characters of `as`, `as` within 64 of `from`, `export` within
 * 64 of `*`, and `*` within 64 of `from`. The 64-character window is an
 * accepted limit: a longer gap, including comments, is not selected unless the
 * restricted name or a backslash selects the file.
 */
function hasNamespaceOrExportSyntax(text) {
  let lastStar = -1
  let lastExportEnd = -1
  let lastStarAfterExport = -1
  let lastAsAfterStar = -1
  for (let index = 0; index < text.length; index += 1) {
    const code = text.charCodeAt(index)
    if (code === 42) {
      lastStar = index
      if (lastExportEnd !== -1 && index - lastExportEnd <= 64) {
        lastStarAfterExport = index
      }
    } else if (code === 101 && text.startsWith('export', index)) {
      lastExportEnd = index + 6
    } else if (code === 97 && text.charCodeAt(index + 1) === 115) {
      if (lastStar !== -1 && index - lastStar - 1 <= 64) {
        lastAsAfterStar = index + 2
      }
    } else if (code === 102 && text.startsWith('from', index)) {
      if (lastAsAfterStar !== -1 && index - lastAsAfterStar <= 64) return true
      if (lastStarAfterExport !== -1 && index - lastStarAfterExport - 1 <= 64) {
        return true
      }
    }
  }
  return false
}

/**
 * Reports whether a file's text is a candidate: it may contain a restricted
 * import, or the pattern selects a file that may contain a namespace import or
 * `export *`. The check is purely textual, with no whitespace or comment
 * handling. Paths match case-sensitively in the rule and patterns
 * case-insensitively, while the prefilter compares both without case so it can
 * only select more files, never fewer. A backslash anywhere in the file selects
 * it, since an escaped specifier decodes to a restricted module name. An
 * `importNames` entry also needs a restricted name or bounded
 * namespace/`export *` syntax.
 *
 * @param {string} text The file's source text.
 * @param {RestrictedToken[] | null} tokens Tokens from {@link restrictedModuleTokens}.
 * @returns {boolean} `true` when the file must be linted.
 */
export function isRestrictedCandidate(text, tokens) {
  if (tokens === null) return true
  if (text.includes('\\')) return true
  const loweredText = text.toLowerCase()
  let hasNamedImportSyntax
  for (const token of tokens) {
    const module = token.text.toLowerCase()
    if (!loweredText.includes(module)) continue
    if (token.importNames === null) return true
    if (token.importNames.some((name) => loweredText.includes(name.toLowerCase()))) return true
    if (hasNamedImportSyntax === undefined) {
      hasNamedImportSyntax = hasNamespaceOrExportSyntax(loweredText)
    }
    if (hasNamedImportSyntax) return true
  }
  return false
}

/**
 * Filters runtime files down to those whose text can contain a restricted
 * module name. A `null` token list conservatively returns every file.
 *
 * @param {string[]} files Absolute paths to runtime source files.
 * @param {RestrictedToken[] | null} tokens Tokens from {@link restrictedModuleTokens}.
 * @param {(filePath: string) => string} [readText] Source reader, injectable for tests.
 * @returns {string[]} Candidate files to lint.
 */
export function prefilterFiles(
  files,
  tokens,
  readText = (filePath) => readFileSync(filePath, 'utf8'),
) {
  if (tokens === null) return [...files]
  return files.filter((filePath) => isRestrictedCandidate(readText(filePath), tokens))
}

/**
 * Lints only the candidate runtime files of one scope.
 *
 * @param {import('eslint').ESLint} eslint Configured ESLint instance.
 * @param {string[]} files Enumerated runtime files of the scope.
 * @param {RestrictedToken[] | null} tokens Tokens from {@link restrictedModuleTokens}.
 * @param {(filePath: string) => string} [readText] Source reader, injectable for tests.
 * @returns {Promise<{enumeratedCount: number, candidateCount: number, results: import('eslint').ESLint.LintResult[]}>}
 *   Enumerated and candidate counts with the lint results.
 */
export async function scanRuntimeScope(eslint, files, tokens, readText) {
  const candidates = prefilterFiles(files, tokens, readText)
  const results = candidates.length === 0 ? [] : await eslint.lintFiles(candidates)
  return {
    enumeratedCount: files.length,
    candidateCount: candidates.length,
    results,
  }
}

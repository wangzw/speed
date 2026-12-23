/**
 * Structural guard: the table pager belongs to ui-kit.
 *
 * MUI's pagination actions move focus off a direction the moment it becomes
 * unavailable (natively disabled or aria-disabled), and drop it to the
 * document body when both directions are unavailable. TablePager replaces
 * those actions; every other runtime source reaches the footer through
 * TablePager or a DataTable `pagination` prop. Both ESLint surfaces therefore
 * enable `no-restricted-imports` over their runtime src and exempt exactly one
 * source, `packages/ui-kit/src/components/TablePager.tsx`.
 *
 * The cases below load the real configs through ESLint, at real file paths
 * under each config's cwd, so they check the shipped configuration rather than
 * a copy of its rule table. A config that stops enabling the rule, widens the
 * exemption to the rest of ui-kit, or lets the exception reach the demo host
 * is red here.
 *
 * The scan case enumerates both runtime scopes, prefilters the files by the
 * module names in the loaded rule options, and expects no hit. It is the TDD
 * evidence for the change that moves the consumers onto TablePager: before
 * that lands, the accounts page and DataTable still import MUI's pager, and
 * this case fails naming them.
 */
import { ESLint } from 'eslint'
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, relative, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  demoRuntimeFiles,
  isRestrictedCandidate,
  loadRestrictedModuleTokens,
  prefilterFiles,
  restrictedModuleTokens,
  RULE_ID,
  scanRuntimeScope,
  webRuntimeFiles,
} from './restricted-pagination-imports.mjs'

const webRoot = join(dirname(fileURLToPath(import.meta.url)), '..')
const demoWebRoot = join(webRoot, '..', 'starters', 'demo', 'web')

/** The workspace config, anchored at web/ as `pnpm -C web lint` runs it. */
const webEslint = new ESLint({ cwd: webRoot })

/** The demo host's config, which imports the web config wholesale. */
const demoEslint = new ESLint({ cwd: demoWebRoot })

/**
 * The same two configs with only the guarded rule enabled at run time. The
 * scan lints only the candidate files the prefilter selects, so running the
 * other rules there would repeat the lint leg's work; the config, its file
 * scopes and the rule's resolved options are still the shipped ones.
 */
function scanInstance(cwd) {
  return new ESLint({
    cwd,
    ruleFilter: ({ ruleId }) => ruleId === RULE_ID,
  })
}

/** A path under the web workspace. */
function webPath(...segments) {
  return join(webRoot, ...segments)
}

/** A path under the demo host. */
function demoPath(...segments) {
  return join(demoWebRoot, ...segments)
}

/** The restricted-import reports one source draws at one file path. */
async function restrictedMessages(eslint, filePath, code) {
  const [result] = await eslint.lintText(code, { filePath })
  return result.messages.filter((message) => message.ruleId === RULE_ID)
}

/** A default import of `@pager` written at the top of a source. */
function defaultImport(module) {
  return `import Pager from '${module}'\nexport default Pager\n`
}

const webRulePath = webPath('packages', 'admin-ui', 'src', 'AccountsPage.tsx')
const demoRulePath = demoPath('src', 'pages', 'x.tsx')

const runtimeScopes = [
  {
    label: 'web packages',
    root: webRoot,
    eslint: webEslint,
    representativePath: webRulePath,
    runtimeFiles: webRuntimeFiles,
    fixturePaths: (root, suffix) => {
      const src = join(root, 'packages', 'admin-ui', 'src')
      return {
        planted: join(src, `__restricted-pager-probe-${suffix}.tsx`),
        clean: join(src, `__restricted-pager-clean-${suffix}.ts`),
        excluded: [
          join(src, `__restricted-pager-probe-${suffix}.test.tsx`),
          join(src, `__restricted-pager-probe-${suffix}.spec.ts`),
          join(src, 'test-utils', `__restricted-pager-probe-${suffix}.ts`),
        ],
      }
    },
  },
  {
    label: 'demo host',
    root: demoWebRoot,
    eslint: demoEslint,
    representativePath: demoRulePath,
    runtimeFiles: demoRuntimeFiles,
    fixturePaths: (root, suffix) => {
      const src = join(root, 'src')
      return {
        planted: join(src, `__restricted-pager-probe-${suffix}.tsx`),
        clean: join(src, `__restricted-pager-clean-${suffix}.ts`),
        excluded: [
          join(src, `__restricted-pager-probe-${suffix}.test.tsx`),
          join(src, `__restricted-pager-probe-${suffix}.spec.ts`),
          join(src, 'test-utils', `__restricted-pager-probe-${suffix}.ts`),
        ],
      }
    },
  },
]

const WALK_SKIPPED_DIRECTORIES = new Set(['node_modules', 'dist', '.cache', '.git'])

function walkFiles(directory, found = []) {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const fullPath = join(directory, entry.name)
    if (entry.isDirectory()) {
      if (WALK_SKIPPED_DIRECTORIES.has(entry.name)) continue
      walkFiles(fullPath, found)
    } else if (entry.isFile()) {
      found.push(fullPath)
    }
  }
  return found
}

async function loadedRuleOptions(eslint, filePath) {
  const config = await eslint.calculateConfigForFile(filePath)
  return config.rules[RULE_ID].slice(1)
}

function importFormsFromOptions(options) {
  const config = options.find((entry) => Array.isArray(entry?.paths))
  const exactEntry = config.paths.find((entry) => entry.importNames === undefined)
  const namedEntry = config.paths.find((entry) => Array.isArray(entry.importNames))
  const [pattern] = config.patterns[0].group
  return {
    exact: exactEntry.name,
    named: namedEntry.name,
    namedImport: namedEntry.importNames[0],
    deep: pattern.replace('*', 'deep'),
  }
}

function collectOffenders(results) {
  const offenders = []
  for (const result of results) {
    const root = result.filePath.startsWith(demoWebRoot) ? demoWebRoot : webRoot
    for (const message of result.messages) {
      if (message.ruleId === RULE_ID) {
        const display = relative(root, result.filePath).split(sep).join('/')
        offenders.push(`${display}:${message.line}: ${message.message}`)
      }
    }
  }
  return offenders
}

describe('restricted pagination imports', () => {
  it.each([
    '@mui/material/TablePagination',
    '@mui/material/TablePaginationActions',
    '@mui/material/Pagination',
  ])('rejects a default import of %s in a package', async (module) => {
    const messages = await restrictedMessages(
      webEslint,
      webPath('packages', 'admin-ui', 'src', 'AccountsPage.tsx'),
      defaultImport(module),
    )
    expect(messages).toHaveLength(1)
    expect(messages[0].severity).toBe(2)
    expect(messages[0].message).toContain('TablePager')
  })

  it('rejects the pager names from @mui/material and allows other names', async () => {
    const filePath = webPath('packages', 'admin-ui', 'src', 'AccountsPage.tsx')
    const restricted = await restrictedMessages(
      webEslint,
      filePath,
      "import { TablePagination, TablePaginationActions, Pagination, Button } from '@mui/material'\n"
        + 'export const all = [TablePagination, TablePaginationActions, Pagination, Button]\n',
    )
    expect(restricted).toHaveLength(3)
    for (const message of restricted) {
      expect(message.severity).toBe(2)
      expect(message.message).toContain('TablePager')
    }
    const allowed = await restrictedMessages(
      webEslint,
      filePath,
      "import { Button } from '@mui/material'\nexport default Button\n",
    )
    expect(allowed).toEqual([])
  })

  it.each([
    '@mui/material/TablePagination/TablePagination',
    '@mui/material/TablePaginationActions/TablePaginationActions',
    '@mui/material/Pagination/Pagination',
  ])('rejects a deep import of %s in a package', async (module) => {
    const messages = await restrictedMessages(
      webEslint,
      webPath('packages', 'admin-ui', 'src', 'AccountsPage.tsx'),
      defaultImport(module),
    )
    expect(messages).toHaveLength(1)
    expect(messages[0].severity).toBe(2)
  })

  it('exempts only the TablePager source, not the rest of ui-kit', async () => {
    const pagerSource = await restrictedMessages(
      webEslint,
      webPath('packages', 'ui-kit', 'src', 'components', 'TablePager.tsx'),
      defaultImport('@mui/material/TablePagination'),
    )
    expect(pagerSource).toEqual([])
    const dataTable = await restrictedMessages(
      webEslint,
      webPath('packages', 'ui-kit', 'src', 'components', 'DataTable.tsx'),
      defaultImport('@mui/material/TablePagination'),
    )
    expect(dataTable).toHaveLength(1)
    expect(dataTable[0].severity).toBe(2)
  })

  it('rejects a pager import in the demo host', async () => {
    const messages = await restrictedMessages(
      demoEslint,
      demoPath('src', 'pages', 'x.tsx'),
      defaultImport('@mui/material/TablePagination'),
    )
    expect(messages).toHaveLength(1)
    expect(messages[0].severity).toBe(2)
    expect(messages[0].message).toContain('TablePager')
  })

  it('leaves test sources outside the runtime scope', async () => {
    for (const filePath of [
      webPath('packages', 'admin-ui', 'src', 'AccountsPage.test.tsx'),
      webPath('packages', 'admin-ui', 'src', 'AccountsPage.browser.test.tsx'),
      webPath('packages', 'admin-ui', 'test-utils', 'accounts-page.ts'),
    ]) {
      expect(
        await restrictedMessages(
          webEslint,
          filePath,
          defaultImport('@mui/material/TablePagination'),
        ),
        filePath,
      ).toEqual([])
    }
    expect(
      await restrictedMessages(
        demoEslint,
        demoPath('src', 'pages', 'x.test.tsx'),
        defaultImport('@mui/material/TablePagination'),
      ),
    ).toEqual([])
  })

  it('finds no pager import in either runtime scope', async () => {
    const webScan = scanInstance(webRoot)
    const demoScan = scanInstance(demoWebRoot)
    const webScanResult = await scanRuntimeScope(
      webScan,
      webRuntimeFiles(webRoot),
      await loadRestrictedModuleTokens(webScan, webRulePath),
    )
    const demoScanResult = await scanRuntimeScope(
      demoScan,
      demoRuntimeFiles(demoWebRoot),
      await loadRestrictedModuleTokens(demoScan, demoRulePath),
    )
    expect(webScanResult.enumeratedCount).toBeGreaterThan(0)
    expect(demoScanResult.enumeratedCount).toBeGreaterThan(0)
    expect(webScanResult.candidateCount).toBeLessThanOrEqual(webScanResult.enumeratedCount)
    expect(demoScanResult.candidateCount).toBeLessThanOrEqual(demoScanResult.enumeratedCount)
    expect(webScanResult.results).toHaveLength(webScanResult.candidateCount)
    expect(demoScanResult.results).toHaveLength(demoScanResult.candidateCount)
    const offenders = collectOffenders([
      ...webScanResult.results,
      ...demoScanResult.results,
    ])
    expect(
      offenders,
      'import the footer through TablePager or a DataTable pagination prop, '
        + 'so a direction that becomes unavailable keeps its focus',
    ).toEqual([])
  })

  /** A planted pager import in either runtime scope is selected and reported. */
  it('still fails when a pager import is planted in each runtime scope', async () => {
    for (const scope of runtimeScopes) {
      const suffix = `${process.pid}-${Date.now()}-${Math.random().toString(16).slice(2)}`
      const tmpRoot = mkdtempSync(join(tmpdir(), `pager-import-scan-${suffix}-`))
      try {
        const paths = scope.fixturePaths(tmpRoot, suffix)
        for (const filePath of [paths.planted, ...paths.excluded]) {
          mkdirSync(dirname(filePath), { recursive: true })
        }
        const { exact } = importFormsFromOptions(
          await loadedRuleOptions(scope.eslint, scope.representativePath),
        )
        writeFileSync(paths.planted, defaultImport(exact))
        writeFileSync(paths.clean, 'export const clean = 1\n')
        for (const filePath of paths.excluded) {
          writeFileSync(filePath, defaultImport(exact))
        }
        const enumerated = scope.runtimeFiles(tmpRoot)
        expect(enumerated, scope.label).toEqual([paths.planted, paths.clean].sort())
        const eslint = scanInstance(scope.root)
        const tokens = await loadRestrictedModuleTokens(eslint, scope.representativePath)
        expect(prefilterFiles(enumerated, tokens), scope.label).toEqual([paths.planted])
        const messages = await restrictedMessages(
          scope.eslint,
          scope.representativePath,
          readFileSync(paths.planted, 'utf8'),
        )
        expect(messages, scope.label).toHaveLength(1)
        expect(messages[0].severity, scope.label).toBe(2)
        expect(messages[0].message, scope.label).toContain('TablePager')
      } finally {
        rmSync(tmpRoot, { recursive: true, force: true })
      }
    }
  })

  /** The enumeration covers every file whose resolved config enables the rule. */
  it('enumerates every file the configuration applies the rule to', async () => {
    for (const scope of runtimeScopes) {
      const enumerated = new Set(scope.runtimeFiles(scope.root))
      const representativeOptions = await loadedRuleOptions(
        scope.eslint,
        scope.representativePath,
      )
      let enabledCount = 0
      for (const filePath of walkFiles(scope.root)) {
        const config = await scope.eslint.calculateConfigForFile(filePath)
        const rule = config?.rules?.[RULE_ID]
        if (!Array.isArray(rule) || rule[0] === 0 || rule[0] === 'off') continue
        enabledCount += 1
        const display = relative(scope.root, filePath).split(sep).join('/')
        expect(enumerated.has(filePath), `${scope.label} ${display}`).toBe(true)
        expect(rule.slice(1), `${scope.label} ${display}`).toEqual(representativeOptions)
      }
      expect(enabledCount, scope.label).toBeGreaterThan(0)
    }
  })
})

describe('the pager-import prefilter', () => {
  /** Both scopes' tokens match the configured restricted path names. */
  it('derives every restricted module name from the loaded rule options', async () => {
    for (const scope of runtimeScopes) {
      const options = await loadedRuleOptions(scope.eslint, scope.representativePath)
      const tokens = await loadRestrictedModuleTokens(scope.eslint, scope.representativePath)
      expect(tokens, scope.label).toEqual(restrictedModuleTokens(options))
      const tokenTexts = tokens.map((token) => token.text)
      const configuredNames = options.flatMap((entry) =>
        (entry.paths ?? []).map((restrictedPath) => restrictedPath.name))
      for (const name of configuredNames) {
        expect(tokenTexts, scope.label).toContain(name)
      }
    }
  })

  /** Tokens come from the supplied options, not a hard-coded module list. */
  it('uses only the module names the supplied rule options configure', () => {
    const tokens = restrictedModuleTokens([
      {
        paths: [{ name: '@example/pager' }],
        patterns: [{ group: ['@example/pager/actions/*'] }],
      },
    ])
    expect(tokens).toEqual([
      { text: '@example/pager', importNames: null },
      { text: '@example/pager/actions', importNames: null },
    ])
    expect(isRestrictedCandidate("import Pager from '@example/pager/actions/deep'", tokens)).toBe(true)
    expect(isRestrictedCandidate("import Button from '@example/other'", tokens)).toBe(false)
  })

  /** An importNames entry needs a restricted name, namespace, export all or escape. */
  it('does not select a module name of an importNames entry on its own', async () => {
    const tokens = restrictedModuleTokens([
      { paths: [{ name: '@example/material', importNames: ['Pager', 'Actions'] }] },
    ])
    const allowed = [
      "import { Button } from '@example/material'\n",
      "import Button from '@example/material'\nexport default Button\n",
    ]
    for (const code of allowed) {
      expect(isRestrictedCandidate(code, tokens), code).toBe(false)
      expect(prefilterFiles(['/virtual/allowed.ts'], tokens, () => code)).toEqual([])
    }
    for (const scope of runtimeScopes) {
      const options = await loadedRuleOptions(scope.eslint, scope.representativePath)
      const loadedTokens = await loadRestrictedModuleTokens(scope.eslint, scope.representativePath)
      const namedEntry = options
        .flatMap((entry) => entry.paths ?? [])
        .find((entry) => Array.isArray(entry.importNames))
      const allowedImport = `import { Button } from '${namedEntry.name}'\nexport default Button\n`
      expect(isRestrictedCandidate(allowedImport, loadedTokens), scope.label).toBe(false)
      expect(
        await restrictedMessages(scope.eslint, scope.representativePath, allowedImport),
        scope.label,
      ).toEqual([])
    }
  })

  /** Each form that the named-import restriction refuses is selected and reported. */
  it('selects and reports the four forms of an importNames entry in both scopes', async () => {
    const escapeFirstCharacter = (name) =>
      `\\u${name.charCodeAt(0).toString(16).padStart(4, '0')}${name.slice(1)}`
    for (const scope of runtimeScopes) {
      const options = await loadedRuleOptions(scope.eslint, scope.representativePath)
      const tokens = await loadRestrictedModuleTokens(scope.eslint, scope.representativePath)
      const namedEntry = options
        .flatMap((entry) => entry.paths ?? [])
        .find((entry) => Array.isArray(entry.importNames))
      const [restrictedName] = namedEntry.importNames
      const module = namedEntry.name
      const forms = [
        ['restricted name', `import { ${restrictedName} } from '${module}'\nexport default ${restrictedName}\n`],
        ['namespace', `import * as Material from '${module}'\nexport default Material\n`],
        ['export all', `export * from '${module}'\n`],
        ['escaped identifier', `import { ${escapeFirstCharacter(restrictedName)} } from '${module}'\nexport default ${restrictedName}\n`],
      ]
      for (const [form, code] of forms) {
        const label = `${scope.label} ${form}`
        const filePath = `/virtual/${scope.label}-${form}.ts`
        expect(isRestrictedCandidate(code, tokens), label).toBe(true)
        expect(prefilterFiles([filePath], tokens, () => code), label).toEqual([filePath])
        const messages = await restrictedMessages(
          scope.eslint,
          scope.representativePath,
          code,
        )
        expect(messages, label).not.toEqual([])
        expect(messages[0].severity, label).toBe(2)
      }
    }
  })

  /** A module name with a backslash anywhere is a candidate for an importNames entry. */
  it('selects an importNames module when the text holds any backslash', () => {
    const tokens = restrictedModuleTokens([
      { paths: [{ name: '@example/material', importNames: ['Pager'] }] },
    ])
    const code = "import Pager from '@example/material'\nexport const label = '\\n'\n"
    expect(isRestrictedCandidate(code, tokens)).toBe(true)
  })

  /** A pattern without importNames still selects any occurrence of its prefix. */
  it('keeps a plain pattern selection unchanged', () => {
    const tokens = restrictedModuleTokens([
      { patterns: [{ group: ['@example/pager/*'], message: 'no pager' }] },
    ])
    expect(isRestrictedCandidate("import Pager from '@example/pager/anything'", tokens)).toBe(true)
  })

  /** A pattern with no literal prefix conservatively keeps every file. */
  it('keeps every file when a pattern has no literal prefix', () => {
    const tokens = restrictedModuleTokens([{ patterns: [{ group: ['*pager*'] }] }])
    expect(tokens).toBeNull()
    expect(prefilterFiles(['/a.ts', '/b.ts'], tokens, () => '')).toEqual(['/a.ts', '/b.ts'])
  })

  /** The rule matches patterns without case, so the prefilter does too. */
  it('selects and rejects a case variant of a restricted deep path', async () => {
    for (const scope of runtimeScopes) {
      const options = await loadedRuleOptions(scope.eslint, scope.representativePath)
      const tokens = await loadRestrictedModuleTokens(scope.eslint, scope.representativePath)
      const { deep } = importFormsFromOptions(options)
      const code = defaultImport(deep.toUpperCase())
      const filePath = `/virtual/${scope.label}-case-variant.ts`
      expect(isRestrictedCandidate(code, tokens), scope.label).toBe(true)
      expect(prefilterFiles([filePath], tokens, () => code), scope.label).toEqual([filePath])
      const messages = await restrictedMessages(
        scope.eslint,
        scope.representativePath,
        code,
      )
      expect(messages, scope.label).toHaveLength(1)
      expect(messages[0].severity, scope.label).toBe(2)
    }
  })

  /** Escaped specifiers decode to restricted names and stay candidates. */
  it('selects and rejects escaped restricted specifiers in both scopes', async () => {
    const escapes = [
      ['unicode at', (specifier) => specifier.replace('@', '\\u0040')],
      ['hex e', (specifier) => specifier.replace('e', '\\x65')],
      ['escaped slash', (specifier) => specifier.replaceAll('/', '\\/')],
    ]
    for (const scope of runtimeScopes) {
      const options = await loadedRuleOptions(scope.eslint, scope.representativePath)
      const tokens = await loadRestrictedModuleTokens(scope.eslint, scope.representativePath)
      const { exact } = importFormsFromOptions(options)
      for (const [escapeName, escape] of escapes) {
        const specifier = escape(exact)
        const forms = [
          ['import', `import Pager from '${specifier}'`],
          ['export from', `export { default as Pager } from '${specifier}'`],
          ['import equals require', `import Pager = require('${specifier}')`],
          ['dynamic import', `export const pager = import('${specifier}')`],
          ['require call', `export const pager = require('${specifier}')`],
        ]
        for (const [form, code] of forms) {
          const label = `${scope.label} ${escapeName} ${form}`
          const filePath = `/virtual/${scope.label}-${escapeName}-${form}.ts`
          expect(isRestrictedCandidate(code, tokens), label).toBe(true)
          expect(
            prefilterFiles([filePath], tokens, () => code),
            label,
          ).toEqual([filePath])
        }
        const messages = await restrictedMessages(
          scope.eslint,
          scope.representativePath,
          defaultImport(specifier),
        )
        expect(messages, `${scope.label} ${escapeName}`).toHaveLength(1)
        expect(messages[0].severity, `${scope.label} ${escapeName}`).toBe(2)
      }
    }
  })

  /** No lexing: a backslash anywhere in the file makes it a candidate. */
  it('selects a file that holds a backslash anywhere', () => {
    const plain = restrictedModuleTokens([{ paths: [{ name: '@example/pager' }] }])
    expect(isRestrictedCandidate("export const pattern = '\\u0040example'\n", plain)).toBe(true)
    const named = restrictedModuleTokens([
      { paths: [{ name: '@example/material', importNames: ['Pager'] }] },
    ])
    expect(
      isRestrictedCandidate(
        "import Button from '@example/material'\nexport const label = '\\u0040'\n",
        named,
      ),
    ).toBe(true)
  })

  /** A long run of line comments after a keyword cannot trigger backtracking. */
  it('returns quickly for thirty repeated comment lines after a keyword', () => {
    const tokens = restrictedModuleTokens([{ paths: [{ name: '@example/pager' }] }])
    const text = `// copied from ${'// x '.repeat(30)}\n`
    expect(isRestrictedCandidate(text, tokens)).toBe(false)
  })

  /** One-megabyte comment-only inputs are not candidates. */
  it('returns false for one-megabyte comment-only text', () => {
    const tokens = restrictedModuleTokens([
      { paths: [{ name: '@mui/material', importNames: ['TablePagination'] }] },
    ])
    const megabyte = 1024 * 1024
    const inputs = [
      ['from comments', '// from\n'.repeat(Math.ceil(megabyte / 8)), false],
      ['star comments', '// *\n'.repeat(Math.ceil(megabyte / 5)), false],
      [
        'module then star comments',
        "// '@mui/material'\n" + '// *\n'.repeat(Math.ceil(megabyte / 5)),
        false,
      ],
    ]
    for (const [label, text, expected] of inputs) {
      expect(isRestrictedCandidate(text, tokens), `${label} (${text.length} chars)`).toBe(expected)
    }
  })

  /** One-megabyte runs of `*as` or `**as` without `from` are not candidates. */
  it('does not select one-megabyte runs of namespace-like tokens', () => {
    const tokens = restrictedModuleTokens([
      { paths: [{ name: '@mui/material', importNames: ['TablePagination'] }] },
    ])
    const megabyte = 1024 * 1024
    const prefix = "// '@mui/material'\n"
    const bodyLength = megabyte - prefix.length
    for (const unit of ['*as', '**as']) {
      const text = prefix + unit.repeat(Math.ceil(bodyLength / unit.length)).slice(0, bodyLength)
      expect(isRestrictedCandidate(text, tokens)).toBe(false)
    }
  })

  /**
   * TypeScript treats U+200B and U+0085 as whitespace, and the prefilter tests
   * substrings instead of leaving whitespace or comments to a lexer.
   */
  it('selects and reports every import form TypeScript accepts', async () => {
    for (const scope of runtimeScopes) {
      const options = await loadedRuleOptions(scope.eslint, scope.representativePath)
      const tokens = await loadRestrictedModuleTokens(scope.eslint, scope.representativePath)
      const { exact, named, namedImport, deep } = importFormsFromOptions(options)
      const escapedDeep = exact.replace('@', '\\u0040')
      const escapedNamed = named.replace('@', '\\u0040')
      const forms = [
        ['namespace U+200B', `import *\u200Bas Mat from '${named}'\nexport default Mat\n`],
        ['namespace U+0085', `import *\u0085as Mat from '${named}'\nexport default Mat\n`],
        ['export U+200B', `export\u200B* from '${named}'\n`],
        ['export U+0085', `export\u0085* from '${named}'\n`],
        ['escaped after from U+200B', `import P from\u200B'${escapedDeep}'\nexport default P\n`],
        ['escaped after from U+0085', `import P from\u0085'${escapedDeep}'\nexport default P\n`],
        ['escaped side-effect U+200B', `import\u200B'${escapedDeep}'\n`],
        ['namespace comment', `import * /* c */ as Mat from '${named}'\nexport default Mat\n`],
        ['namespace nospace', `import*as Mat from'${named}'\nexport default Mat\n`],
        ['default and namespace', `import D, * as Mat from '${named}'\nexport default [D, Mat]\n`],
        ['import type namespace', `import type * as Mat from '${named}'\nexport type T = Mat.Theme\n`],
        ['export block comment star', `export /* x */ * from '${named}'\n`],
        ['export newline star', `export\n*\nfrom\n'${named}'\n`],
        ['export type star', `export type * from '${named}'\n`],
        ['export type star as', `export type * as ns from '${named}'\n`],
        ['namespace export alias', `export * as ns from '${named}'\n`],
        ['named export from', `export { ${namedImport} } from '${named}'\n`],
        ['export default from deep', `export { default } from '${deep}'\n`],
        ['named alias', `import { ${namedImport} as P } from '${named}'\nexport default P\n`],
        ['import type named', `import type { ${namedImport} } from '${named}'\nexport type T = ${namedImport}\n`],
        ['inline type named', `import { type ${namedImport} } from '${named}'\nexport type T = ${namedImport}\n`],
        ['string import name', `import { "${namedImport}" as P } from '${named}'\nexport default P\n`],
        ['line-continued import name', `import { "${namedImport.slice(0, 5)}\\\n${namedImport.slice(5)}" as P } from '${named}'\nexport default P\n`],
        ['escaped import name', `import { \\u0054${namedImport.slice(1)} } from '${named}'\nexport default ${namedImport}\n`],
        ['escaped import name braced', `import { \\u{54}${namedImport.slice(1)} } from '${named}'\nexport default ${namedImport}\n`],
        ['escaped module specifier', `import { ${namedImport} } from '${escapedNamed}'\nexport default ${namedImport}\n`],
        ['escaped module namespace', `import * as Mat from '${named.replace('a', '\\x61')}'\nexport default Mat\n`],
        ['escaped deep slash', `import P from '${exact.replaceAll('/', '\\/')}'\nexport default P\n`],
        ['escaped side-effect deep', `import '${escapedDeep}'\n`],
        ['escaped export star', `export * from '${escapedNamed}'\n`],
        ['escaped after block comment', `import P from /* c */ '${escapedDeep}'\nexport default P\n`],
        ['escaped after line comment', `import P from // c\n '${escapedDeep}'\nexport default P\n`],
        ['escaped close brace from', `import {${namedImport}}from'${escapedDeep}'\nexport default ${namedImport}\n`],
        ['import equals deep', `import P = require('${exact}')\nexport default P\n`],
        ['import equals escaped', `import P = require('${escapedDeep}')\nexport default P\n`],
        ['leading space specifier', `import { ${namedImport} } from ' ${named}'\nexport default ${namedImport}\n`],
        ['jsx alias', `import { ${namedImport} as P } from '${named}'\nexport const X = () => <P count={1} page={0} rowsPerPage={1} onPageChange={() => {}} />\n`],
      ]
      for (const [form, code] of forms) {
        const label = `${scope.label} ${form}`
        const filePath = `/virtual/${scope.label}-${form}.ts`
        expect(isRestrictedCandidate(code, tokens), label).toBe(true)
        expect(prefilterFiles([filePath], tokens, () => code), label).toEqual([filePath])
        const messages = await restrictedMessages(
          scope.eslint,
          scope.representativePath,
          code,
        )
        expect(messages, label).not.toEqual([])
        expect(messages[0].severity, label).toBe(2)
      }
    }
  })

  /** Every checked import form is a candidate and reports under the real configs. */
  it('selects every import form the rule checks in both scopes', async () => {
    for (const scope of runtimeScopes) {
      const options = await loadedRuleOptions(scope.eslint, scope.representativePath)
      const tokens = await loadRestrictedModuleTokens(scope.eslint, scope.representativePath)
      const { exact, named, namedImport, deep } = importFormsFromOptions(options)
      const forms = [
        ['named', `import { ${namedImport} } from '${named}'`],
        ['default', `import Pager from '${exact}'`],
        ['namespace', `import * as Pager from '${exact}'`],
        ['side-effect', `import '${exact}'`],
        ['import type', `import type { ${namedImport} } from '${named}'`],
        ['export named from', `export { ${namedImport} } from '${named}'`],
        ['export all from', `export * from '${exact}'`],
        ['import equals require', `import Pager = require('${exact}')\nexport default Pager\n`],
        ['single quotes', `import Pager from '${exact}'`],
        ['double quotes', `import Pager from "${exact}"`],
        ['multi-line', `import {\n  ${namedImport},\n} from '${named}'`],
        ['pattern deep import', `import Pager from '${deep}'`],
      ]
      for (const [form, code] of forms) {
        const filePath = `/virtual/${scope.label}-${form}.ts`
        expect(isRestrictedCandidate(code, tokens), `${scope.label} ${form}`).toBe(true)
        expect(
          prefilterFiles([filePath], tokens, () => code),
          `${scope.label} ${form}`,
        ).toEqual([filePath])
        expect(
          await restrictedMessages(scope.eslint, scope.representativePath, code),
          `${scope.label} ${form}`,
        ).not.toEqual([])
      }
    }
  })

  /** An empty candidate list skips lintFiles instead of linting the directory. */
  it('does not call lintFiles when no file is a candidate', async () => {
    let lintFilesCalled = false
    const eslint = {
      async lintFiles() {
        lintFilesCalled = true
        return []
      },
    }
    const scan = await scanRuntimeScope(eslint, ['/virtual/clean.ts'], [], () => 'export const ok = 1\n')
    expect(lintFilesCalled).toBe(false)
    expect(scan).toEqual({
      enumeratedCount: 1,
      candidateCount: 0,
      results: [],
    })
  })
})

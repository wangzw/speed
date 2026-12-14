import { execFile } from 'node:child_process'
import { mkdir, readdir, rm, writeFile } from 'node:fs/promises'
import { join } from 'node:path'

import {
  ARTIFACT_ROOT,
  BINARY_NAME,
  FACTOR_SEED_NAME,
  HARNESS_DIR,
  MANIFEST_PATH,
  REPO_ROOT,
  SAML_SIGNER_NAME,
  SERVER_DIR,
  WEB_DIR,
} from './fixtures/paths'
import {
  aggregateFailures,
  BUILD_MAX_BUFFER_BYTES,
  BUILD_TIMEOUT_MS,
  type BuildOutput,
  type BuildTask,
  goBuildWidths,
  scheduleBuilds,
  successfulStderr,
} from './fixtures/build-runner'
import { FRONT_END_BUILD_ARGS } from './fixtures/front-end-build'
import { GATE_JOBS_ENV, parseGateJobs } from './fixtures/gate-jobs'
import {
  removeExpiredPerSpecDirectories,
  removeExpiredRunDirectories,
} from './fixtures/retention'

function runBuild(
  file: string,
  args: readonly string[],
  cwd: string,
  env: NodeJS.ProcessEnv = {},
): Promise<BuildOutput> {
  return new Promise((resolve) => {
    execFile(
      file,
      [...args],
      {
        cwd,
        env: { ...process.env, ...env },
        timeout: BUILD_TIMEOUT_MS,
        maxBuffer: BUILD_MAX_BUFFER_BYTES,
      },
      (error, stdout, stderr) => {
        resolve({
          stdout,
          stderr,
          error: error === null ? null : new Error(error.message),
        })
      },
    )
  })
}

export default async function globalSetup(): Promise<void> {
  const gateJobs = parseGateJobs(process.env[GATE_JOBS_ENV])

  const expired = await removeExpiredRunDirectories()
  for (const path of expired) {
    process.stderr.write(`[e2e] removed expired run directory: ${path}\n`)
  }
  const expiredPerSpec = await removeExpiredPerSpecDirectories()
  for (const path of expiredPerSpec) {
    process.stderr.write(`[e2e] removed expired per-spec directory: ${path}\n`)
  }

  await mkdir(HARNESS_DIR, { recursive: true })

  // The front end must be built before the Go binary embeds it, into server/dist-e2e rather than the dev tree. Empty the directory first: vite's empty-outdir safeguard keeps the placeholders go:embed needs, so a build over a previous bundle would leave stale hashed files. The tracked placeholder.txt stays because go:embed refuses an empty directory.
  const bundleDir = join(SERVER_DIR, 'dist-e2e')
  await mkdir(bundleDir, { recursive: true })
  const stale = await readdir(bundleDir)
  await Promise.all(
    stale
      .filter((name) => name !== 'placeholder.txt')
      .map((name) => rm(join(bundleDir, name), { recursive: true, force: true })),
  )

  const widths = goBuildWidths(gateJobs)
  const binary = join(HARNESS_DIR, BINARY_NAME)
  const samlSigner = join(HARNESS_DIR, SAML_SIGNER_NAME)
  const factorSeed = join(HARNESS_DIR, FACTOR_SEED_NAME)
  const tasks: BuildTask[] = [
    {
      id: 'front-end',
      what: 'building the demo front end',
      run: () =>
        runBuild('pnpm', FRONT_END_BUILD_ARGS, REPO_ROOT, {
          DEMO_WEB_OUT_DIR: bundleDir,
        }),
    },
    {
      id: 'e2e-binary',
      what: 'building the e2e binary',
      dependsOn: ['front-end'],
      goWidth: widths.e2eBinary,
      run: () =>
        runBuild(
          'go',
          [
            '-C',
            SERVER_DIR,
            'build',
            `-p=${widths.e2eBinary}`,
            '-tags',
            'e2e',
            '-o',
            binary,
            '.',
          ],
          REPO_ROOT,
          { GOMAXPROCS: String(widths.e2eBinary) },
        ),
    },
    {
      id: 'saml-signer',
      what: 'building the SAML signing helper',
      goWidth: widths.helper,
      run: () =>
        runBuild(
          'go',
          [
            '-C',
            SERVER_DIR,
            'build',
            `-p=${widths.helper}`,
            '-o',
            samlSigner,
            './e2e/samlsign',
          ],
          REPO_ROOT,
          { GOMAXPROCS: String(widths.helper) },
        ),
    },
    {
      id: 'factor-seed',
      what: 'building the factor seeding helper',
      goWidth: widths.helper,
      run: () =>
        runBuild(
          'go',
          [
            '-C',
            SERVER_DIR,
            'build',
            `-p=${widths.helper}`,
            '-o',
            factorSeed,
            './e2e/factorseed',
          ],
          REPO_ROOT,
          { GOMAXPROCS: String(widths.helper) },
        ),
    },
  ]

  const results = await scheduleBuilds(tasks, gateJobs)
  const standardError = successfulStderr(results)
  if (standardError !== '') {
    process.stderr.write(standardError)
  }
  const failure = aggregateFailures(results)
  if (failure !== null) {
    throw failure
  }

  const manifest = {
    binary,
    factorSeed,
    samlSigner,
    artifactsRoot: ARTIFACT_ROOT,
    repoRoot: REPO_ROOT,
    serverDir: SERVER_DIR,
    webDir: WEB_DIR,
    builtAt: new Date().toISOString(),
  }
  await writeFile(
    MANIFEST_PATH,
    `${JSON.stringify(manifest, null, 2)}\n`,
    { encoding: 'utf8', mode: 0o600 },
  )
}

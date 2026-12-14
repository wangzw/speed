import { describe, expect, it } from 'vitest'

import {
  aggregateFailures,
  type BuildOutput,
  type BuildTask,
  goBuildWidths,
  scheduleBuilds,
  successfulStderr,
  warningLines,
} from './build-runner'

const CLEAN: BuildOutput = { stdout: '', stderr: '' }

function flush(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 0))
}

interface DeferredBuild {
  readonly promise: Promise<BuildOutput>
  readonly resolve: (output: BuildOutput) => void
}

function deferredBuild(): DeferredBuild {
  let resolve: (output: BuildOutput) => void = () => undefined
  const promise = new Promise<BuildOutput>((done) => {
    resolve = done
  })
  return { promise, resolve }
}

describe('warningLines', () => {
  it.each([
    'warning: generated file changed',
    'WARNING: generated file changed',
    'Warn: deprecated option',
    '[warn] unused export',
    'plugin warning about output',
    'warning without a colon',
  ])('detects the warning line %j', (line) => {
    expect(warningLines(`${line}\n`)).toEqual([line])
  })

  it.each([
    '',
    'built successfully',
    '0 warnings reported',
    'compiler: no problems',
  ])('ignores clean output %j', (output) => {
    expect(warningLines(output)).toEqual([])
  })
})

describe('goBuildWidths', () => {
  it.each<[number, number, number]>([
    [1, 1, 1],
    [2, 1, 1],
    [3, 1, 1],
    [4, 2, 1],
    [8, 6, 1],
    [16, 14, 1],
  ])('allocates widths for GATE_JOBS=%d', (gateJobs, e2eBinary, helper) => {
    expect(goBuildWidths(gateJobs)).toEqual({ e2eBinary, helper })
  })
})

describe('scheduleBuilds dependencies', () => {
  it('starts independent builds without waiting and starts the e2e binary only after the front end succeeds', async () => {
    const frontEnd = deferredBuild()
    const e2eBinary = deferredBuild()
    const samlSigner = deferredBuild()
    const factorSeed = deferredBuild()
    const started: string[] = []
    const tasks: BuildTask[] = [
      {
        id: 'front-end',
        what: 'building the demo front end',
        run: () => {
          started.push('front-end')
          return frontEnd.promise
        },
      },
      {
        id: 'e2e-binary',
        what: 'building the e2e binary',
        dependsOn: ['front-end'],
        goWidth: 2,
        run: () => {
          started.push('e2e-binary')
          return e2eBinary.promise
        },
      },
      {
        id: 'saml-signer',
        what: 'building the SAML signing helper',
        goWidth: 1,
        run: () => {
          started.push('saml-signer')
          return samlSigner.promise
        },
      },
      {
        id: 'factor-seed',
        what: 'building the factor seeding helper',
        goWidth: 1,
        run: () => {
          started.push('factor-seed')
          return factorSeed.promise
        },
      },
    ]

    const scheduled = scheduleBuilds(tasks, 4)
    await flush()
    expect(started).toEqual(['front-end', 'saml-signer', 'factor-seed'])

    frontEnd.resolve(CLEAN)
    await flush()
    expect(started).toEqual([
      'front-end',
      'saml-signer',
      'factor-seed',
      'e2e-binary',
    ])

    e2eBinary.resolve(CLEAN)
    samlSigner.resolve(CLEAN)
    factorSeed.resolve(CLEAN)
    const results = await scheduled
    expect(results.map((result) => [result.task.id, result.state])).toEqual([
      ['front-end', 'succeeded'],
      ['e2e-binary', 'succeeded'],
      ['saml-signer', 'succeeded'],
      ['factor-seed', 'succeeded'],
    ])
  })

  it('does not start the e2e binary when the front end fails', async () => {
    const started: string[] = []
    const tasks: BuildTask[] = [
      {
        id: 'front-end',
        what: 'building the demo front end',
        run: async () => {
          started.push('front-end')
          return { stdout: '', stderr: '', error: new Error('exit 1') }
        },
      },
      {
        id: 'e2e-binary',
        what: 'building the e2e binary',
        dependsOn: ['front-end'],
        goWidth: 2,
        run: async () => {
          started.push('e2e-binary')
          return CLEAN
        },
      },
      {
        id: 'saml-signer',
        what: 'building the SAML signing helper',
        goWidth: 1,
        run: async () => {
          started.push('saml-signer')
          return CLEAN
        },
      },
      {
        id: 'factor-seed',
        what: 'building the factor seeding helper',
        goWidth: 1,
        run: async () => {
          started.push('factor-seed')
          return CLEAN
        },
      },
    ]

    const results = await scheduleBuilds(tasks, 4)
    expect(started).toEqual(['front-end', 'saml-signer', 'factor-seed'])
    expect(results.map((result) => [result.task.id, result.state])).toEqual([
      ['front-end', 'failed'],
      ['e2e-binary', 'skipped'],
      ['saml-signer', 'succeeded'],
      ['factor-seed', 'succeeded'],
    ])
    const message = aggregateFailures(results)?.message ?? ''
    expect(message).toContain('building the demo front end failed: exit 1')
    expect(message).toContain(
      'building the e2e binary was not started because building the demo front end failed.',
    )
  })

  it('lets independent builds complete when a helper fails', async () => {
    const tasks: BuildTask[] = [
      {
        id: 'front-end',
        what: 'building the demo front end',
        run: async () => CLEAN,
      },
      {
        id: 'e2e-binary',
        what: 'building the e2e binary',
        dependsOn: ['front-end'],
        goWidth: 2,
        run: async () => CLEAN,
      },
      {
        id: 'saml-signer',
        what: 'building the SAML signing helper',
        goWidth: 1,
        run: async () => ({ stdout: '', stderr: '', error: new Error('exit 2') }),
      },
      {
        id: 'factor-seed',
        what: 'building the factor seeding helper',
        goWidth: 1,
        run: async () => CLEAN,
      },
    ]

    const results = await scheduleBuilds(tasks, 4)
    expect(results.map((result) => [result.task.id, result.state])).toEqual([
      ['front-end', 'succeeded'],
      ['e2e-binary', 'succeeded'],
      ['saml-signer', 'failed'],
      ['factor-seed', 'succeeded'],
    ])
    expect(aggregateFailures(results)?.message).toBe(
      'building the SAML signing helper failed: exit 2\nstandard output:\n\nstandard error:\n',
    )
  })
})

describe('scheduleBuilds Go width budget', () => {
  it.each([1, 2, 3, 4, 8, 16])(
    'keeps active Go widths within GATE_JOBS=%d',
    async (gateJobs) => {
      const widths = goBuildWidths(gateJobs)
      const pending = new Map<string, () => void>()
      const startedWidths: Array<{ id: string; width: number }> = []
      const activeIds = new Set<string>()
      let activeWidth = 0
      let maxActiveWidth = 0

      const makeTask = (
        id: string,
        what: string,
        width: number | undefined,
        dependsOn?: string[],
      ): BuildTask => ({
        id,
        what,
        ...(dependsOn === undefined ? {} : { dependsOn }),
        ...(width === undefined ? {} : { goWidth: width }),
        run: () => {
          if (width !== undefined) {
            startedWidths.push({ id, width })
            activeWidth += width
            activeIds.add(id)
            maxActiveWidth = Math.max(maxActiveWidth, activeWidth)
          }
          return new Promise<BuildOutput>((resolve) => {
            pending.set(id, () => {
              if (width !== undefined) {
                activeWidth -= width
                activeIds.delete(id)
              }
              resolve(CLEAN)
            })
          })
        },
      })

      const tasks: BuildTask[] = [
        makeTask('front-end', 'building the demo front end', undefined),
        makeTask(
          'e2e-binary',
          'building the e2e binary',
          widths.e2eBinary,
          ['front-end'],
        ),
        makeTask(
          'saml-signer',
          'building the SAML signing helper',
          widths.helper,
        ),
        makeTask(
          'factor-seed',
          'building the factor seeding helper',
          widths.helper,
        ),
      ]

      const scheduled = scheduleBuilds(tasks, gateJobs)
      await flush()

      const releaseFrontEnd = pending.get('front-end')
      pending.delete('front-end')
      releaseFrontEnd?.()
      await flush()

      if (gateJobs >= 3) {
        expect(activeIds).toEqual(
          new Set(['e2e-binary', 'saml-signer', 'factor-seed']),
        )
        expect(activeWidth).toBe(gateJobs)
      } else {
        expect(activeIds.has('e2e-binary')).toBe(false)
      }

      for (let round = 0; round < tasks.length + 1; round += 1) {
        for (const [id, release] of [...pending]) {
          pending.delete(id)
          release()
        }
        await flush()
      }
      expect(pending.size).toBe(0)

      const results = await scheduled
      expect(results.map((result) => result.state)).toEqual([
        'succeeded',
        'succeeded',
        'succeeded',
        'succeeded',
      ])
      for (const started of startedWidths) {
        expect(started.width).toBeGreaterThanOrEqual(1)
        if (started.id === 'e2e-binary') {
          expect(started.width).toBe(Math.max(1, gateJobs - 2))
        } else {
          expect(started.width).toBe(1)
        }
      }
      expect(startedWidths.map((started) => started.id).sort()).toEqual([
        'e2e-binary',
        'factor-seed',
        'saml-signer',
      ])
      expect(maxActiveWidth).toBeLessThanOrEqual(gateJobs)
    },
  )
})

describe('scheduleBuilds failures and warnings', () => {
  it.each([
    { stream: 'stdout', line: 'warning: generated file changed' },
    { stream: 'stderr', line: 'WARN: deprecated option' },
  ])(
    'fails every task type when $stream reports a warning',
    async ({ stream, line }) => {
      const whats = [
        'building the demo front end',
        'building the e2e binary',
        'building the SAML signing helper',
        'building the factor seeding helper',
      ]
      const tasks: BuildTask[] = whats.map((what, index) => ({
        id: `task-${index}`,
        what,
        run: async () => ({
          stdout: stream === 'stdout' ? `${line}\n` : 'ok\n',
          stderr: stream === 'stderr' ? `${line}\n` : '',
        }),
      }))
      const results = await scheduleBuilds(tasks, 4)
      expect(results.map((result) => result.state)).toEqual([
        'failed',
        'failed',
        'failed',
        'failed',
      ])
      for (const result of results) {
        expect(result.failure).toContain(
          `${result.task.what} reported warning(s)`,
        )
        expect(result.failure).toContain(line)
      }
    },
  )

  it('succeeds when every stream is clean', async () => {
    const results = await scheduleBuilds(
      [
        {
          id: 'front-end',
          what: 'building the demo front end',
          run: async () => ({ stdout: 'built\n', stderr: 'compiler info\n' }),
        },
      ],
      4,
    )
    expect(results[0]?.state).toBe('succeeded')
    expect(aggregateFailures(results)).toBeNull()
    expect(successfulStderr(results)).toBe('compiler info\n')
  })

  it('preserves whole stdout and stderr in a command failure message', async () => {
    const results = await scheduleBuilds(
      [
        {
          id: 'e2e-binary',
          what: 'building the e2e binary',
          run: async () => ({
            stdout: 'out line 1\nout line 2\n',
            stderr: 'err line\n',
            error: new Error('Command failed: go build'),
          }),
        },
      ],
      4,
    )
    const expected =
      'building the e2e binary failed: Command failed: go build\n' +
      'standard output:\nout line 1\nout line 2\n\n' +
      'standard error:\nerr line\n'
    expect(results[0]?.state).toBe('failed')
    expect(results[0]?.failure).toBe(expected)
    expect(aggregateFailures(results)?.message).toBe(expected)
  })

  it('waits for every started build to settle before reporting a failure', async () => {
    const first = deferredBuild()
    const second = deferredBuild()
    let settled = false
    const scheduled = scheduleBuilds(
      [
        {
          id: 'saml-signer',
          what: 'building the SAML signing helper',
          goWidth: 1,
          run: () => first.promise,
        },
        {
          id: 'factor-seed',
          what: 'building the factor seeding helper',
          goWidth: 1,
          run: () => second.promise,
        },
      ],
      4,
    ).then((results) => {
      settled = true
      return results
    })
    await flush()

    first.resolve({ stdout: '', stderr: '', error: new Error('exit 1') })
    await flush()
    expect(settled).toBe(false)

    second.resolve(CLEAN)
    const results = await scheduled
    expect(settled).toBe(true)
    expect(results.map((result) => result.state)).toEqual([
      'failed',
      'succeeded',
    ])
  })

  it('orders aggregate failures and successful stderr by declaration regardless of completion order', async () => {
    const outcomes: Record<string, BuildOutput> = {
      'front-end': { stdout: '', stderr: 'front-diagnostic\n' },
      'e2e-binary': { stdout: '', stderr: 'warning: binary warning\n' },
      'saml-signer': { stdout: '', stderr: 'saml-diagnostic' },
      'factor-seed': {
        stdout: 'factor out\n',
        stderr: 'factor err\n',
        error: new Error('exit 2'),
      },
    }
    const whats: Record<string, string> = {
      'front-end': 'building the demo front end',
      'e2e-binary': 'building the e2e binary',
      'saml-signer': 'building the SAML signing helper',
      'factor-seed': 'building the factor seeding helper',
    }
    const ids = ['front-end', 'e2e-binary', 'saml-signer', 'factor-seed']

    const runInOrder = async (order: string[]) => {
      const pending = new Map<string, DeferredBuild>()
      const tasks: BuildTask[] = ids.map((id) => ({
        id,
        what: whats[id] ?? id,
        run: () => {
          const deferred = deferredBuild()
          pending.set(id, deferred)
          return deferred.promise
        },
      }))
      const scheduled = scheduleBuilds(tasks, 4)
      for (const id of order) {
        pending.get(id)?.resolve(outcomes[id] ?? CLEAN)
        await flush()
      }
      const results = await scheduled
      return {
        ids: results.map((result) => result.task.id),
        failure: aggregateFailures(results)?.message ?? '',
        stderr: successfulStderr(results),
      }
    }

    const forward = await runInOrder(ids)
    const reverse = await runInOrder([...ids].reverse())

    expect(forward.ids).toEqual(ids)
    expect(reverse.ids).toEqual(ids)
    expect(reverse.failure).toBe(forward.failure)
    expect(reverse.stderr).toBe(forward.stderr)
    expect(forward.stderr).toBe('front-diagnostic\nsaml-diagnostic\n')

    const warningAt = forward.failure.indexOf('building the e2e binary')
    const failureAt = forward.failure.indexOf(
      'building the factor seeding helper failed: exit 2',
    )
    expect(warningAt).toBeGreaterThanOrEqual(0)
    expect(failureAt).toBeGreaterThan(warningAt)
    expect(forward.failure).toContain('warning: binary warning')
    expect(forward.failure).toContain(
      'standard output:\nfactor out\n\nstandard error:\nfactor err\n',
    )
  })
})

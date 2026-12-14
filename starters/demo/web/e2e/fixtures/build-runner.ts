/** Milliseconds a single global-setup build may run before it is killed. */
export const BUILD_TIMEOUT_MS = 10 * 60_000

/** Maximum bytes of standard output or standard error buffered for one build. */
export const BUILD_MAX_BUFFER_BYTES = 32 * 1024 * 1024

const WARNING_LINE = /(^|[\s[])(warning|warn)(:|\b)/i

/** Returns the non-empty output lines that name a warning. */
export function warningLines(output: string): string[] {
  return output
    .split('\n')
    .map((line) => line.trimEnd())
    .filter((line) => line !== '' && WARNING_LINE.test(line))
}

/** Go build widths derived from the gate's CPU budget. */
export interface GoBuildWidths {
  readonly e2eBinary: number
  readonly helper: number
}

/** Splits `gateJobs` between the e2e binary and the independent helper builds. */
export function goBuildWidths(gateJobs: number): GoBuildWidths {
  return {
    e2eBinary: Math.max(1, gateJobs - 2),
    helper: 1,
  }
}

/** Captured streams and launch error of one build command. */
export interface BuildOutput {
  readonly stdout: string
  readonly stderr: string
  readonly error?: Error | null
}

/** One build command in the global-setup dependency graph. */
export interface BuildTask {
  readonly id: string
  readonly what: string
  readonly dependsOn?: readonly string[]
  readonly goWidth?: number
  readonly run: () => Promise<BuildOutput>
}

/** Final state of one build task. */
export type BuildState = 'succeeded' | 'failed' | 'skipped'

/** Settled outcome of one build task, including its failure entry when it did not succeed. */
export interface SettledBuild {
  readonly task: BuildTask
  readonly state: BuildState
  readonly output: BuildOutput
  readonly failure?: string
}

type TaskState = 'pending' | 'running' | BuildState

function settleBuild(task: BuildTask, output: BuildOutput): SettledBuild {
  if (output.error !== undefined && output.error !== null) {
    return {
      task,
      state: 'failed',
      output,
      failure:
        `${task.what} failed: ${output.error.message}\nstandard output:\n` +
        `${output.stdout}\nstandard error:\n${output.stderr}`,
    }
  }
  const warnings = [...warningLines(output.stdout), ...warningLines(output.stderr)]
  if (warnings.length > 0) {
    return {
      task,
      state: 'failed',
      output,
      failure:
        `${task.what} reported warning(s); warnings are first-class and fail ` +
        `the harness until they are fixed:\n${warnings.join('\n')}`,
    }
  }
  return { task, state: 'succeeded', output }
}

/**
 * Runs the ready tasks concurrently while keeping the sum of running Go build
 * widths at most `gateJobs`, and resolves in declaration order once every
 * started task has settled. A task whose prerequisite did not succeed is
 * reported skipped and never started.
 */
export async function scheduleBuilds(
  tasks: readonly BuildTask[],
  gateJobs: number,
): Promise<SettledBuild[]> {
  const states: TaskState[] = tasks.map(() => 'pending')
  const results: Array<SettledBuild | undefined> = tasks.map(() => undefined)
  const indexById = new Map<string, number>()
  tasks.forEach((task, index) => {
    indexById.set(task.id, index)
  })
  const running = new Set<Promise<void>>()
  let activeGoWidth = 0

  const taskAt = (index: number): BuildTask | undefined => tasks[index]

  const firstFailedPrerequisite = (dependencyId: string): BuildTask | undefined => {
    const index = indexById.get(dependencyId)
    if (index === undefined) {
      return undefined
    }
    const dependency = taskAt(index)
    if (dependency === undefined) {
      return undefined
    }
    const state = states[index]
    if (state === 'failed') {
      return dependency
    }
    if (state === 'skipped') {
      for (const nested of dependency.dependsOn ?? []) {
        const failed = firstFailedPrerequisite(nested)
        if (failed !== undefined) {
          return failed
        }
      }
      return dependency
    }
    return undefined
  }

  const skip = (index: number, task: BuildTask, failure: string): void => {
    results[index] = {
      task,
      state: 'skipped',
      output: { stdout: '', stderr: '' },
      failure,
    }
    states[index] = 'skipped'
  }

  const start = (index: number, task: BuildTask): void => {
    states[index] = 'running'
    const width = task.goWidth
    if (width !== undefined) {
      activeGoWidth += width
    }
    let signal: () => void = () => undefined
    const done = new Promise<void>((resolve) => {
      signal = resolve
    })
    running.add(done)
    void (async () => {
      let output: BuildOutput
      try {
        output = await task.run()
      } catch (error) {
        output = {
          stdout: '',
          stderr: '',
          error: error instanceof Error ? error : new Error(String(error)),
        }
      }
      if (width !== undefined) {
        activeGoWidth -= width
      }
      const settled = settleBuild(task, output)
      results[index] = settled
      states[index] = settled.state
      running.delete(done)
      signal()
    })()
  }

  while (true) {
    let progressed = true
    while (progressed) {
      progressed = false
      for (let index = 0; index < tasks.length; index += 1) {
        if (states[index] !== 'pending') {
          continue
        }
        const task = taskAt(index)
        if (task === undefined) {
          continue
        }
        let waiting = false
        let failure: string | undefined
        for (const dependencyId of task.dependsOn ?? []) {
          const dependencyIndex = indexById.get(dependencyId)
          if (dependencyIndex === undefined) {
            failure = `${task.what} was not started because its prerequisite ${dependencyId} did not succeed.`
            break
          }
          const dependencyState = states[dependencyIndex]
          if (dependencyState === 'failed' || dependencyState === 'skipped') {
            const failed = firstFailedPrerequisite(dependencyId)
            failure = `${
              task.what
            } was not started because ${failed?.what ?? dependencyId} failed.`
            break
          }
          if (dependencyState !== 'succeeded') {
            waiting = true
          }
        }
        if (failure !== undefined) {
          skip(index, task, failure)
          progressed = true
          continue
        }
        if (waiting) {
          continue
        }
        const width = task.goWidth
        if (width !== undefined && activeGoWidth + width > gateJobs) {
          continue
        }
        start(index, task)
        progressed = true
      }
    }
    if (running.size === 0) {
      break
    }
    await Promise.race(running)
  }

  for (let index = 0; index < tasks.length; index += 1) {
    if (states[index] === 'pending') {
      const task = taskAt(index)
      if (task !== undefined) {
        skip(
          index,
          task,
          `${task.what} was not started because its prerequisites did not succeed.`,
        )
      }
    }
  }

  const settled: SettledBuild[] = []
  for (let index = 0; index < tasks.length; index += 1) {
    const result = results[index]
    if (result !== undefined) {
      settled.push(result)
    }
  }
  return settled
}

/**
 * Returns one error carrying every failed or skipped build's entry in
 * declaration order, or null when all builds succeeded.
 */
export function aggregateFailures(results: readonly SettledBuild[]): Error | null {
  const failures: string[] = []
  for (const result of results) {
    if (result.failure !== undefined) {
      failures.push(result.failure)
    }
  }
  if (failures.length === 0) {
    return null
  }
  return new Error(failures.join('\n\n'))
}

/**
 * Concatenates the standard error of successful builds in declaration order,
 * with each non-empty stream ending in a newline.
 */
export function successfulStderr(results: readonly SettledBuild[]): string {
  let output = ''
  for (const result of results) {
    if (result.state !== 'succeeded') {
      continue
    }
    const stderr = result.output.stderr
    if (stderr.trim() === '') {
      continue
    }
    output += stderr.endsWith('\n') ? stderr : `${stderr}\n`
  }
  return output
}

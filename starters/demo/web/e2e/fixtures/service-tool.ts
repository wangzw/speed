import {
  request as httpRequest,
  type IncomingMessage,
} from 'node:http'
import { request as httpsRequest } from 'node:https'

/** The demo server origin and tenant a third-party tool is configured for. */
export interface ServiceToolOptions {
  /** The server origin every path is resolved against. */
  readonly origin: string
  /** The tenant name sent in `X-Tenant` on resource calls. */
  readonly tenant: string
}

/** The status and problem type of a resource call. */
export interface ServiceToolCallAnswer {
  /** The HTTP status of the answer. */
  readonly status: number
  /** The problem document's `type` on a refusal, empty otherwise. */
  readonly problemType: string
}

/** The status, token-endpoint error code and access token of an exchange. */
export interface ServiceTokenAnswer {
  /** The HTTP status of the token endpoint's answer. */
  readonly status: number
  /** The token endpoint's `error` code on a refusal, empty otherwise. */
  readonly error: string
  /** The answer's `access_token` on a 200 answer. */
  readonly accessToken?: string
  /** The answer's `refresh_token` when one is present. */
  readonly refreshToken?: string
  /** The answer's `expires_in` lifetime in seconds when one is present. */
  readonly expiresIn?: number
}

/** A third-party tool that presents a service account's secret or access token. */
export interface ServiceTool {
  /** Calls a path relative to the origin with a secret as the bearer credential. */
  callWithSecret(path: string, secret: string): Promise<ServiceToolCallAnswer>
  /** Exchanges an account id and secret at a token endpoint path for an access token. */
  exchange(
    tokenPath: string,
    accountID: string,
    secret: string,
  ): Promise<ServiceTokenAnswer>
  /** Calls a path relative to the origin with an access token as the bearer credential. */
  callWithToken(
    path: string,
    accessToken: string,
  ): Promise<ServiceToolCallAnswer>
}

interface RawAnswer {
  readonly status: number
  readonly body: string
}

function sendRequest(
  url: URL,
  init: {
    readonly method: string
    readonly headers: Readonly<Record<string, string>>
    readonly body?: string
  },
): Promise<RawAnswer> {
  return new Promise((resolve, reject) => {
    const onResponse = (response: IncomingMessage): void => {
      const chunks: Buffer[] = []
      response.on('data', (chunk: Buffer) => chunks.push(chunk))
      response.on('end', () => {
        resolve({
          status: response.statusCode ?? 0,
          body: Buffer.concat(chunks).toString('utf8'),
        })
      })
      response.on('error', reject)
    }
    const outgoing =
      url.protocol === 'https:'
        ? httpsRequest(
            url,
            { method: init.method, headers: init.headers },
            onResponse,
          )
        : httpRequest(
            url,
            { method: init.method, headers: init.headers },
            onResponse,
          )
    outgoing.on('error', reject)
    if (init.body !== undefined) outgoing.write(init.body)
    outgoing.end()
  })
}

function stringMember(body: string, name: string): string {
  try {
    const parsed: unknown = JSON.parse(body)
    if (typeof parsed !== 'object' || parsed === null) return ''
    const value = (parsed as Record<string, unknown>)[name]
    return typeof value === 'string' ? value : ''
  } catch {
    return ''
  }
}

function parseObject(body: string): Record<string, unknown> {
  let parsed: unknown
  try {
    parsed = JSON.parse(body) as unknown
  } catch {
    throw new Error(`the token endpoint answered no JSON: ${body}`)
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    throw new Error(`the token endpoint answered no JSON object: ${body}`)
  }
  return parsed as Record<string, unknown>
}

/**
 * Creates the third-party tool stand-in for one server origin and tenant.
 * Callers pass paths relative to the origin; refusals are returned as data
 * with the status and problem type or token-endpoint error code.
 */
export function startServiceTool(options: ServiceToolOptions): ServiceTool {
  const origin = new URL(options.origin)

  function target(path: string): URL {
    if (
      !path.startsWith('/') ||
      path.startsWith('//') ||
      path.startsWith('/\\')
    ) {
      throw new Error(`the path ${path} must be a path relative to the origin`)
    }
    const url = new URL(path, origin)
    if (url.origin !== origin.origin) {
      throw new Error(`the path ${path} resolves outside the origin`)
    }
    return url
  }

  async function call(
    path: string,
    credential: string,
  ): Promise<ServiceToolCallAnswer> {
    const answer = await sendRequest(target(path), {
      method: 'GET',
      headers: {
        Accept: 'application/json',
        Authorization: `Bearer ${credential}`,
        'X-Tenant': options.tenant,
      },
    })
    return {
      status: answer.status,
      problemType: answer.status >= 400 ? stringMember(answer.body, 'type') : '',
    }
  }

  return {
    callWithSecret(path, secret) {
      return call(path, secret)
    },
    async exchange(tokenPath, accountID, secret) {
      const body = new URLSearchParams({
        grant_type: 'client_credentials',
      }).toString()
      const basic = Buffer.from(`${accountID}:${secret}`, 'utf8').toString(
        'base64',
      )
      const answer = await sendRequest(target(tokenPath), {
        method: 'POST',
        headers: {
          Accept: 'application/json',
          Authorization: `Basic ${basic}`,
          'Content-Type': 'application/x-www-form-urlencoded',
          'Content-Length': String(Buffer.byteLength(body)),
        },
        body,
      })
      if (answer.status !== 200) {
        return { status: answer.status, error: stringMember(answer.body, 'error') }
      }
      const document = parseObject(answer.body)
      const accessToken = document.access_token
      if (typeof accessToken !== 'string' || accessToken === '') {
        throw new Error(
          `the token endpoint answered no access token: ${answer.body}`,
        )
      }
      const refreshToken = document.refresh_token
      const expiresIn = document.expires_in
      return {
        status: answer.status,
        error: '',
        accessToken,
        ...(typeof refreshToken === 'string' && refreshToken !== ''
          ? { refreshToken }
          : {}),
        ...(typeof expiresIn === 'number' ? { expiresIn } : {}),
      }
    },
    callWithToken(path, accessToken) {
      return call(path, accessToken)
    },
  }
}

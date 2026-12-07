import { randomBytes } from 'node:crypto'
import {
  createServer,
  request as httpRequest,
  type IncomingHttpHeaders,
  type IncomingMessage,
  type ServerResponse,
} from 'node:http'
import { request as httpsRequest } from 'node:https'

import { base64url, close, listen, s256 } from './identity-provider'

export interface PKCEPair {
  readonly verifier: string
  readonly challenge: string
  readonly method: 'S256'
}

export function createPKCE(): PKCEPair {
  const verifier = base64url(randomBytes(32))
  return { verifier, challenge: s256(verifier), method: 'S256' }
}

export type OAuthCallback =
  | { readonly kind: 'code'; readonly code: string }
  | {
      readonly kind: 'error'
      readonly error: string
      readonly description?: string
    }

export interface OAuthTokens {
  readonly accessToken: string
  readonly tokenType: string
  readonly expiresIn: number
  readonly refreshToken?: string
}

export interface OAuthClientOptions {
  readonly issuer: string
  readonly authorizationEndpoint: string
  readonly tokenEndpoint: string
  readonly clientID?: string
  readonly redirectPath?: string
}

export interface AuthorizationURLInput {
  readonly clientID?: string
  readonly redirectURI?: string
  readonly resource?: string
  readonly extraParams?: Readonly<Record<string, string>>
}

export interface OperationCall {
  readonly url: string
  readonly method?: string
  readonly headers?: Readonly<Record<string, string>>
  readonly body?: string
}

export interface OperationResponse {
  readonly status: number
  readonly headers: IncomingHttpHeaders
  readonly body: string
}

export interface OAuthClient {
  readonly redirectURI: string
  readonly state: string
  readonly pkce: PKCEPair
  authorizationURL(input?: AuthorizationURLInput): string
  waitForRedirect(): Promise<OAuthCallback>
  redeem(
    callback: OAuthCallback,
    input?: { readonly resource?: string },
  ): Promise<OAuthTokens>
  refresh(input?: { readonly refreshToken?: string }): Promise<OAuthTokens>
  callOperation(call: OperationCall | string): Promise<OperationResponse>
  dispose(): Promise<void>
}

interface TextAnswer {
  readonly status: number
  readonly headers: IncomingHttpHeaders
  readonly body: string
}

interface AuthorizationRequestState {
  readonly clientID: string
  readonly redirectURI: string
  readonly resource: string | undefined
}

type Settlement =
  | { readonly ok: true; readonly callback: OAuthCallback }
  | { readonly ok: false; readonly error: Error }

interface Waiter {
  readonly resolve: (callback: OAuthCallback) => void
  readonly reject: (error: Error) => void
}

function sendRequest(
  url: URL,
  init: {
    readonly method: string
    readonly headers?: Readonly<Record<string, string>>
    readonly body?: string
  },
): Promise<TextAnswer> {
  return new Promise((resolve, reject) => {
    const onResponse = (response: IncomingMessage): void => {
      const chunks: Buffer[] = []
      response.on('data', (chunk: Buffer) => chunks.push(chunk))
      response.on('end', () => {
        resolve({
          status: response.statusCode ?? 0,
          headers: response.headers,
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

function postForm(endpoint: string, form: URLSearchParams): Promise<TextAnswer> {
  const body = form.toString()
  return sendRequest(new URL(endpoint), {
    method: 'POST',
    headers: {
      'Content-Type': 'application/x-www-form-urlencoded',
      'Content-Length': String(Buffer.byteLength(body)),
    },
    body,
  })
}

function parseTokens(answer: TextAnswer): OAuthTokens {
  if (answer.status !== 200) {
    throw new Error(
      `the token endpoint answered ${answer.status}: ${answer.body}`,
    )
  }
  let payload: {
    readonly access_token?: unknown
    readonly token_type?: unknown
    readonly expires_in?: unknown
    readonly refresh_token?: unknown
  }
  try {
    payload = JSON.parse(answer.body) as typeof payload
  } catch {
    throw new Error(`the token endpoint answered no JSON: ${answer.body}`)
  }
  if (typeof payload.access_token !== 'string' || payload.access_token === '') {
    throw new Error(`the token endpoint answered no access token: ${answer.body}`)
  }
  return {
    accessToken: payload.access_token,
    tokenType:
      typeof payload.token_type === 'string' ? payload.token_type : 'Bearer',
    expiresIn: typeof payload.expires_in === 'number' ? payload.expires_in : 0,
    ...(typeof payload.refresh_token === 'string'
      ? { refreshToken: payload.refresh_token }
      : {}),
  }
}

function writeText(
  response: ServerResponse,
  status: number,
  body: string,
): void {
  response.writeHead(status, {
    'Content-Type': 'text/plain; charset=utf-8',
    'Content-Length': Buffer.byteLength(body),
    'Cache-Control': 'no-store',
  })
  response.end(body)
}

export async function startOAuthClient(
  options: OAuthClientOptions,
): Promise<OAuthClient> {
  const redirectPath = options.redirectPath ?? '/callback'
  if (!redirectPath.startsWith('/')) {
    throw new Error('the redirect path must start with "/"')
  }

  let state = base64url(randomBytes(32))
  let pkce = createPKCE()

  let settled: Settlement[] = []
  const waiters: Waiter[] = []

  function deliver(waiter: Waiter, settlement: Settlement): void {
    if (settlement.ok) {
      waiter.resolve(settlement.callback)
      return
    }
    waiter.reject(settlement.error)
  }

  function settle(settlement: Settlement): void {
    const waiter = waiters.shift()
    if (waiter === undefined) {
      settled.push(settlement)
      return
    }
    deliver(waiter, settlement)
  }

  const server = createServer((request, response) => {
    const url = new URL(request.url ?? '/', 'http://127.0.0.1')
    if (request.method !== 'GET' || url.pathname !== redirectPath) {
      writeText(response, 404, 'not found')
      return
    }
    const params = url.searchParams
    const presentedState = params.get('state') ?? ''
    if (presentedState !== state) {
      writeText(response, 400, 'the state does not match')
      settle({
        ok: false,
        error: new Error('the callback state does not match the request'),
      })
      return
    }
    const presentedIssuer = params.get('iss') ?? ''
    if (presentedIssuer !== options.issuer) {
      writeText(response, 400, 'the issuer does not match')
      settle({
        ok: false,
        error: new Error('the callback issuer does not match the expected one'),
      })
      return
    }
    const error = params.get('error')
    if (error !== null) {
      const description = params.get('error_description')
      writeText(response, 200, 'The authorization server refused the request.')
      settle({
        ok: true,
        callback:
          description === null
            ? { kind: 'error', error }
            : { kind: 'error', error, description },
      })
      return
    }
    const code = params.get('code')
    if (code === null) {
      writeText(
        response,
        400,
        'the callback carries neither an authorization code nor an error',
      )
      settle({
        ok: false,
        error: new Error(
          'the callback carries neither an authorization code nor an error',
        ),
      })
      return
    }
    writeText(response, 200, 'The authorization response was received.')
    settle({ ok: true, callback: { kind: 'code', code } })
  })

  try {
    await listen(server, 0)
  } catch (error) {
    await close(server)
    throw error
  }
  const address = server.address()
  if (address === null || typeof address === 'string') {
    await close(server)
    throw new Error('the OAuth client did not bind a TCP address')
  }
  const redirectURI = `http://127.0.0.1:${address.port}${redirectPath}`

  let request: AuthorizationRequestState | undefined
  let tokens: OAuthTokens | undefined
  let disposed = false

  return {
    redirectURI,
    get state(): string {
      return state
    },
    get pkce(): PKCEPair {
      return pkce
    },
    authorizationURL(input?: AuthorizationURLInput): string {
      state = base64url(randomBytes(32))
      pkce = createPKCE()
      const clientID = input?.clientID ?? options.clientID
      if (clientID === undefined || clientID === '') {
        throw new Error('the authorization URL needs a client identifier')
      }
      const requestedRedirect = input?.redirectURI ?? redirectURI
      const url = new URL(options.authorizationEndpoint)
      url.searchParams.set('response_type', 'code')
      url.searchParams.set('client_id', clientID)
      url.searchParams.set('redirect_uri', requestedRedirect)
      url.searchParams.set('state', state)
      url.searchParams.set('code_challenge', pkce.challenge)
      url.searchParams.set('code_challenge_method', pkce.method)
      if (input?.resource !== undefined) {
        url.searchParams.set('resource', input.resource)
      }
      for (const [name, value] of Object.entries(input?.extraParams ?? {})) {
        url.searchParams.set(name, value)
      }
      request = {
        clientID,
        redirectURI: requestedRedirect,
        resource: input?.resource,
      }
      return url.toString()
    },
    waitForRedirect(): Promise<OAuthCallback> {
      if (disposed) {
        return Promise.reject(new Error('the OAuth client was disposed'))
      }
      const buffered = settled.shift()
      if (buffered !== undefined) {
        return buffered.ok
          ? Promise.resolve(buffered.callback)
          : Promise.reject(buffered.error)
      }
      return new Promise<OAuthCallback>((resolve, reject) => {
        waiters.push({ resolve, reject })
      })
    },
    async redeem(
      callback: OAuthCallback,
      input?: { readonly resource?: string },
    ): Promise<OAuthTokens> {
      if (callback.kind === 'error') {
        throw new Error(
          `the authorization request was refused: ${callback.error}`,
        )
      }
      if (request === undefined) {
        throw new Error('no authorization request was built')
      }
      const form = new URLSearchParams({
        grant_type: 'authorization_code',
        code: callback.code,
        redirect_uri: request.redirectURI,
        client_id: request.clientID,
        code_verifier: pkce.verifier,
      })
      const resource = input?.resource ?? request.resource
      if (resource !== undefined) form.set('resource', resource)
      tokens = parseTokens(await postForm(options.tokenEndpoint, form))
      return tokens
    },
    async refresh(input?: { readonly refreshToken?: string }): Promise<OAuthTokens> {
      const refreshToken = input?.refreshToken ?? tokens?.refreshToken
      if (refreshToken === undefined) {
        throw new Error('the client holds no refresh token')
      }
      const clientID = request?.clientID ?? options.clientID
      if (clientID === undefined) {
        throw new Error('the client holds no client identifier')
      }
      const answer = await postForm(
        options.tokenEndpoint,
        new URLSearchParams({
          grant_type: 'refresh_token',
          refresh_token: refreshToken,
          client_id: clientID,
        }),
      )
      const refreshed = parseTokens(answer)
      tokens = {
        accessToken: refreshed.accessToken,
        tokenType: refreshed.tokenType,
        expiresIn: refreshed.expiresIn,
        refreshToken: refreshed.refreshToken ?? refreshToken,
      }
      return tokens
    },
    async callOperation(call: OperationCall | string): Promise<OperationResponse> {
      const operation = typeof call === 'string' ? { url: call } : call
      if (tokens === undefined) {
        throw new Error('the client holds no access token')
      }
      const headers: Record<string, string> = {
        ...(operation.headers ?? {}),
      }
      if (headers.Authorization === undefined && headers.authorization === undefined) {
        headers.Authorization = `Bearer ${tokens.accessToken}`
      }
      const answer = await sendRequest(new URL(operation.url), {
        method: operation.method ?? 'GET',
        headers,
        body: operation.body,
      })
      return {
        status: answer.status,
        headers: answer.headers,
        body: answer.body,
      }
    },
    async dispose(): Promise<void> {
      if (disposed) return
      disposed = true
      settled = []
      const pending = waiters.splice(0)
      for (const waiter of pending) {
        waiter.reject(new Error('the OAuth client was disposed'))
      }
      await close(server)
    },
  }
}

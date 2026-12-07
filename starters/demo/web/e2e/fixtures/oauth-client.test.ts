import { createHash } from 'node:crypto'
import {
  createServer,
  type IncomingHttpHeaders,
  type IncomingMessage,
  type Server,
  type ServerResponse,
} from 'node:http'
import { request as httpRequest } from 'node:http'

import { afterEach, describe, expect, it } from 'vitest'

import { createPKCE, startOAuthClient, type OAuthClient } from './oauth-client'

interface TextResponse {
  readonly status: number
  readonly headers: IncomingHttpHeaders
  readonly body: string
}

interface RecordedRequest {
  readonly method: string
  readonly path: string
  readonly authorization: string | undefined
  readonly form: URLSearchParams
}

interface Stub {
  readonly issuer: string
  readonly authorizationEndpoint: string
  readonly tokenEndpoint: string
  readonly requests: readonly RecordedRequest[]
  stop(): Promise<void>
}

async function readBody(request: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = []
  for await (const chunk of request) {
    chunks.push(typeof chunk === 'string' ? Buffer.from(chunk) : chunk)
  }
  return Buffer.concat(chunks).toString('utf8')
}

function writeJSON(
  response: ServerResponse,
  status: number,
  body: unknown,
): void {
  const payload = JSON.stringify(body)
  response.writeHead(status, {
    'Content-Type': 'application/json',
    'Content-Length': Buffer.byteLength(payload),
  })
  response.end(payload)
}

function send(url: URL): Promise<TextResponse> {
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
    const outgoing = httpRequest(url, { method: 'GET' }, onResponse)
    outgoing.on('error', reject)
    outgoing.end()
  })
}

function stopServer(server: Server): Promise<void> {
  return new Promise((resolve) => {
    server.closeAllConnections()
    server.close(() => resolve())
  })
}

async function startStub(): Promise<Stub> {
  const requests: RecordedRequest[] = []
  let issuer = ''
  const server = createServer((request, response) => {
    void (async () => {
      const url = new URL(request.url ?? '/', 'http://127.0.0.1')
      const body = request.method === 'POST' ? await readBody(request) : ''
      requests.push({
        method: request.method ?? '',
        path: url.pathname,
        authorization: request.headers.authorization,
        form: new URLSearchParams(body),
      })
      if (url.pathname === '/authorize' && request.method === 'GET') {
        const back = new URL(url.searchParams.get('redirect_uri') ?? '')
        back.searchParams.set('code', 'code-1')
        back.searchParams.set('state', url.searchParams.get('state') ?? '')
        back.searchParams.set('iss', issuer)
        response.writeHead(303, { Location: back.toString() }).end()
        return
      }
      if (url.pathname === '/token' && request.method === 'POST') {
        const form = new URLSearchParams(body)
        if (form.get('grant_type') === 'authorization_code') {
          writeJSON(response, 200, {
            access_token: 'access-1',
            token_type: 'Bearer',
            expires_in: 3600,
            refresh_token: 'refresh-1',
          })
          return
        }
        if (form.get('grant_type') === 'refresh_token') {
          writeJSON(response, 200, {
            access_token: 'access-2',
            token_type: 'Bearer',
            expires_in: 3600,
          })
          return
        }
        writeJSON(response, 400, { error: 'unsupported_grant_type' })
        return
      }
      if (url.pathname === '/resource' && request.method === 'GET') {
        writeJSON(response, 200, {
          authorization: request.headers.authorization ?? '',
        })
        return
      }
      response.writeHead(404).end()
    })().catch(() => {
      if (!response.headersSent) {
        response.writeHead(500)
      }
      response.end()
    })
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => resolve())
  })
  const address = server.address()
  if (address === null || typeof address === 'string') {
    await stopServer(server)
    throw new Error('the stub did not bind a TCP address')
  }
  issuer = `http://127.0.0.1:${address.port}`
  return {
    issuer,
    authorizationEndpoint: `${issuer}/authorize`,
    tokenEndpoint: `${issuer}/token`,
    requests,
    stop: () => stopServer(server),
  }
}

let client: OAuthClient | undefined
let stub: Stub | undefined

afterEach(async () => {
  await client?.dispose()
  client = undefined
  await stub?.stop()
  stub = undefined
})

async function start(): Promise<{ client: OAuthClient; stub: Stub }> {
  stub = await startStub()
  client = await startOAuthClient({
    issuer: stub.issuer,
    authorizationEndpoint: stub.authorizationEndpoint,
    tokenEndpoint: stub.tokenEndpoint,
    clientID: 'e2e-cli',
  })
  return { client, stub }
}

describe('the OAuth client fixture', () => {
  it('mints a PKCE verifier whose S256 challenge is its hash', () => {
    const pair = createPKCE()
    expect(pair.verifier).toMatch(/^[A-Za-z0-9_-]{43,128}$/)
    expect(pair.method).toBe('S256')
    expect(pair.challenge).toBe(
      createHash('sha256').update(pair.verifier).digest('base64url'),
    )
  })

  it('builds the authorize URL for the browser', async () => {
    const { client: started } = await start()
    const url = new URL(started.authorizationURL())
    expect(url.searchParams.get('response_type')).toBe('code')
    expect(url.searchParams.get('client_id')).toBe('e2e-cli')
    expect(url.searchParams.get('redirect_uri')).toBe(started.redirectURI)
    expect(url.searchParams.get('state')).toBe(started.state)
    expect(url.searchParams.get('code_challenge')).toBe(started.pkce.challenge)
    expect(url.searchParams.get('code_challenge_method')).toBe('S256')
    expect(url.searchParams.has('code_verifier')).toBe(false)
  })

  it('draws a fresh state and PKCE pair for each authorization request', async () => {
    const { client: started } = await start()
    const first = new URL(started.authorizationURL())
    const second = new URL(started.authorizationURL())

    expect(first.searchParams.get('state')).not.toBe(
      second.searchParams.get('state'),
    )
    expect(first.searchParams.get('code_challenge')).not.toBe(
      second.searchParams.get('code_challenge'),
    )
    expect(started.state).toBe(second.searchParams.get('state'))
    expect(started.pkce.challenge).toBe(
      second.searchParams.get('code_challenge'),
    )
  })

  it('receives the redirect, redeems, refreshes and calls an operation', async () => {
    const { client: started, stub: endpoints } = await start()
    const waiting = started.waitForRedirect()

    const authorize = await send(new URL(started.authorizationURL()))
    expect(authorize.status).toBe(303)
    const location = authorize.headers.location
    if (typeof location !== 'string') {
      throw new Error('the authorization stub answered no location')
    }
    const callbackResponse = await send(new URL(location))
    expect(callbackResponse.status).toBe(200)

    const callback = await waiting
    expect(callback).toEqual({ kind: 'code', code: 'code-1' })

    const tokens = await started.redeem(callback)
    expect(tokens).toMatchObject({
      accessToken: 'access-1',
      tokenType: 'Bearer',
      expiresIn: 3600,
      refreshToken: 'refresh-1',
    })

    const codeRequest = endpoints.requests.find(
      (request) => request.form.get('grant_type') === 'authorization_code',
    )
    expect(codeRequest?.form.get('code')).toBe('code-1')
    expect(codeRequest?.form.get('redirect_uri')).toBe(started.redirectURI)
    expect(codeRequest?.form.get('client_id')).toBe('e2e-cli')
    expect(codeRequest?.form.get('code_verifier')).toBe(started.pkce.verifier)

    const refreshed = await started.refresh()
    expect(refreshed).toMatchObject({
      accessToken: 'access-2',
      refreshToken: 'refresh-1',
    })
    const refreshRequest = endpoints.requests.find(
      (request) => request.form.get('grant_type') === 'refresh_token',
    )
    expect(refreshRequest?.form.get('client_id')).toBe('e2e-cli')
    expect(refreshRequest?.form.get('refresh_token')).toBe('refresh-1')

    const operation = await started.callOperation(`${endpoints.issuer}/resource`)
    expect(operation.status).toBe(200)
    expect(JSON.parse(operation.body)).toEqual({
      authorization: 'Bearer access-2',
    })
  })

  it('refuses a callback whose state is not its own', async () => {
    const { client: started, stub: endpoints } = await start()
    const waiting = started.waitForRedirect()
    const refusal = expect(waiting).rejects.toThrow(/state/)

    const callbackURL = new URL(started.redirectURI)
    callbackURL.searchParams.set('code', 'code-1')
    callbackURL.searchParams.set('state', 'foreign-state')
    callbackURL.searchParams.set('iss', endpoints.issuer)
    const answer = await send(callbackURL)
    expect(answer.status).toBe(400)

    await refusal
  })

  it('refuses a callback whose iss is not its own', async () => {
    const { client: started } = await start()
    const waiting = started.waitForRedirect()
    const refusal = expect(waiting).rejects.toThrow(/issuer/)

    const callbackURL = new URL(started.redirectURI)
    callbackURL.searchParams.set('code', 'code-1')
    callbackURL.searchParams.set('state', started.state)
    callbackURL.searchParams.set('iss', 'https://elsewhere.test')
    const answer = await send(callbackURL)
    expect(answer.status).toBe(400)

    await refusal
  })

  it('reports a refusal and holds no code to redeem', async () => {
    const { client: started, stub: endpoints } = await start()
    const waiting = started.waitForRedirect()

    const callbackURL = new URL(started.redirectURI)
    callbackURL.searchParams.set('error', 'access_denied')
    callbackURL.searchParams.set('state', started.state)
    callbackURL.searchParams.set('iss', endpoints.issuer)
    const answer = await send(callbackURL)
    expect(answer.status).toBe(200)

    const callback = await waiting
    expect(callback).toEqual({ kind: 'error', error: 'access_denied' })
    await expect(started.redeem(callback)).rejects.toThrow(/access_denied/)
  })

  it('closes the callback listener on dispose and rejects a pending wait', async () => {
    const { client: started } = await start()
    const waiting = started.waitForRedirect()
    const refusal = expect(waiting).rejects.toThrow(/disposed/)

    await started.dispose()
    await refusal
    await expect(send(new URL(started.redirectURI))).rejects.toThrow()
    await started.dispose()
  })

  it('takes the client identifier of a self-described client from the request', async () => {
    stub = await startStub()
    const started = await startOAuthClient({
      issuer: stub.issuer,
      authorizationEndpoint: stub.authorizationEndpoint,
      tokenEndpoint: stub.tokenEndpoint,
    })
    client = started

    expect(() => started.authorizationURL()).toThrow(/client identifier/)

    const waiting = started.waitForRedirect()
    const authorize = await send(
      new URL(
        started.authorizationURL({
          clientID: 'https://client.test/client-metadata.json',
        }),
      ),
    )
    const location = authorize.headers.location
    if (typeof location !== 'string') {
      throw new Error('the authorization stub answered no location')
    }
    await send(new URL(location))

    const callback = await waiting
    expect(callback).toEqual({ kind: 'code', code: 'code-1' })
    await started.redeem(callback)
    const codeRequest = stub.requests.find(
      (request) => request.form.get('grant_type') === 'authorization_code',
    )
    expect(codeRequest?.form.get('client_id')).toBe(
      'https://client.test/client-metadata.json',
    )
  })
})

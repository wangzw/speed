import {
  createServer,
  type IncomingHttpHeaders,
  type IncomingMessage,
  type Server,
  type ServerResponse,
} from 'node:http'

import { afterEach, describe, expect, it } from 'vitest'

import { startServiceTool } from './service-tool'

interface RecordedRequest {
  readonly method: string
  readonly path: string
  readonly authorization: string | undefined
  readonly tenant: string | undefined
  readonly contentType: string | undefined
  readonly body: string
}

interface StubAnswer {
  readonly status: number
  readonly headers?: Readonly<Record<string, string>>
  readonly body?: unknown
}

interface Stub {
  readonly origin: string
  readonly requests: readonly RecordedRequest[]
  stop(): Promise<void>
}

function headerValue(value: string | string[] | undefined): string | undefined {
  return Array.isArray(value) ? value[0] : value
}

function readBody(incoming: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = []
    incoming.on('data', (chunk: Buffer) => chunks.push(chunk))
    incoming.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')))
    incoming.on('error', reject)
  })
}

function writeAnswer(response: ServerResponse, answer: StubAnswer): void {
  const headers: Record<string, string> = { ...(answer.headers ?? {}) }
  if (answer.body === undefined) {
    response.writeHead(answer.status, headers).end()
    return
  }
  const text =
    typeof answer.body === 'string' ? answer.body : JSON.stringify(answer.body)
  if (headers['Content-Type'] === undefined) {
    headers['Content-Type'] =
      typeof answer.body === 'string' ? 'text/plain' : 'application/json'
  }
  headers['Content-Length'] = String(Buffer.byteLength(text))
  response.writeHead(answer.status, headers)
  response.end(text)
}

function stopServer(server: Server): Promise<void> {
  return new Promise((resolve) => {
    server.closeAllConnections()
    server.close(() => resolve())
  })
}

async function startStub(
  route: (request: RecordedRequest) => StubAnswer,
): Promise<Stub> {
  const requests: RecordedRequest[] = []
  const server = createServer((incoming, response) => {
    void (async () => {
      const url = new URL(incoming.url ?? '/', 'http://127.0.0.1')
      const body = await readBody(incoming)
      const headers: IncomingHttpHeaders = incoming.headers
      const record: RecordedRequest = {
        method: incoming.method ?? '',
        path: url.pathname,
        authorization: headerValue(headers.authorization),
        tenant: headerValue(headers['x-tenant']),
        contentType: headerValue(headers['content-type']),
        body,
      }
      requests.push(record)
      writeAnswer(response, route(record))
    })().catch(() => {
      if (!response.headersSent) response.writeHead(500)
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
  return {
    origin: `http://127.0.0.1:${address.port}`,
    requests,
    stop: () => stopServer(server),
  }
}

let stub: Stub | undefined

afterEach(async () => {
  await stub?.stop()
  stub = undefined
})

describe('the third-party tool fixture', () => {
  it('sends the secret as the bearer credential with the tenant', async () => {
    stub = await startStub((request) => {
      if (request.path === '/api/v1/tenants/acme/profile') {
        return { status: 200, body: { id: 'acc-1' } }
      }
      return {
        status: 403,
        headers: { 'Content-Type': 'application/problem+json' },
        body: {
          type: 'urn:speed:authz:protected',
          title: 'Forbidden',
          status: 403,
        },
      }
    })
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    const allowed = await tool.callWithSecret(
      '/api/v1/tenants/acme/profile',
      'spd_cs_secret-value',
    )
    expect(allowed).toEqual({ status: 200, problemType: '' })

    const refused = await tool.callWithSecret(
      '/api/v1/tenants/acme/roles',
      'spd_cs_secret-value',
    )
    expect(refused).toEqual({
      status: 403,
      problemType: 'urn:speed:authz:protected',
    })

    expect(stub.requests).toHaveLength(2)
    for (const request of stub.requests) {
      expect(request.method).toBe('GET')
      expect(request.authorization).toBe('Bearer spd_cs_secret-value')
      expect(request.tenant).toBe('acme')
    }
    expect(stub.requests.map((request) => request.path)).toEqual([
      '/api/v1/tenants/acme/profile',
      '/api/v1/tenants/acme/roles',
    ])
  })

  it('refuses a scheme-relative path without sending a request', async () => {
    stub = await startStub(() => ({ status: 200, body: {} }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    await expect(
      tool.callWithSecret('//evil.example/x', 'spd_cs_secret-value'),
    ).rejects.toThrow(/must be a path relative to the origin/)
    await expect(
      tool.callWithToken('/\\evil.example/x', 'access-1'),
    ).rejects.toThrow(/must be a path relative to the origin/)
    expect(stub.requests).toHaveLength(0)
  })

  it('refuses a path that resolves to another origin after normalization', async () => {
    stub = await startStub(() => ({ status: 200, body: {} }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    await expect(
      tool.callWithSecret('/\t/evil.example/x', 'spd_cs_secret-value'),
    ).rejects.toThrow('resolves outside the origin')
    await expect(
      tool.callWithToken('/\n/evil.example/x', 'access-1'),
    ).rejects.toThrow('resolves outside the origin')
    expect(stub.requests).toHaveLength(0)
  })

  it('returns an empty problem type when a 4xx body is not JSON', async () => {
    stub = await startStub(() => ({
      status: 403,
      headers: { 'Content-Type': 'text/html' },
      body: '<html><body>Forbidden</body></html>',
    }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    const answer = await tool.callWithSecret(
      '/api/v1/tenants/acme/roles',
      'spd_cs_secret-value',
    )

    expect(answer).toEqual({ status: 403, problemType: '' })
  })

  it('returns an empty error code when a token refusal body is not JSON', async () => {
    stub = await startStub(() => ({
      status: 401,
      headers: { 'Content-Type': 'text/html' },
      body: '<html><body>Unauthorized</body></html>',
    }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    const answer = await tool.exchange(
      '/api/v1/auth/token',
      'acc-1',
      'wrong-secret',
    )

    expect(answer).toEqual({ status: 401, error: '' })
  })

  it('returns a 401 invalid_token answer as data', async () => {
    stub = await startStub(() => ({
      status: 401,
      headers: {
        'Content-Type': 'application/problem+json',
        'WWW-Authenticate': 'Bearer realm="api", error="invalid_token"',
      },
      body: { type: 'about:blank', title: 'Unauthorized', status: 401 },
    }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    const answer = await tool.callWithToken(
      '/api/v1/tenants/acme/profile',
      'expired-access-token',
    )

    expect(answer).toEqual({ status: 401, problemType: 'about:blank' })
    expect(stub.requests[0]?.authorization).toBe('Bearer expired-access-token')
  })

  it('exchanges the account id and secret for an access token', async () => {
    stub = await startStub(() => ({
      status: 200,
      headers: { 'Content-Type': 'application/json' },
      body: {
        access_token: 'access-1',
        token_type: 'Bearer',
        expires_in: 900,
      },
    }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    const answer = await tool.exchange(
      '/api/v1/auth/token',
      'acc-1',
      'spd_cs_secret-value',
    )

    expect(answer).toEqual({
      status: 200,
      error: '',
      accessToken: 'access-1',
      expiresIn: 900,
    })
    const request = stub.requests[0]
    if (request === undefined) throw new Error('the stub recorded no request')
    expect(request.method).toBe('POST')
    expect(request.path).toBe('/api/v1/auth/token')
    expect(request.authorization).toBe(
      `Basic ${Buffer.from('acc-1:spd_cs_secret-value').toString('base64')}`,
    )
    expect(request.contentType).toBe('application/x-www-form-urlencoded')
    const form = new URLSearchParams(request.body)
    expect(form.get('grant_type')).toBe('client_credentials')
    expect(form.has('client_id')).toBe(false)
    expect(form.has('client_secret')).toBe(false)
  })

  it('reports a refresh token the token endpoint answers', async () => {
    stub = await startStub(() => ({
      status: 200,
      headers: { 'Content-Type': 'application/json' },
      body: {
        access_token: 'access-1',
        refresh_token: 'refresh-1',
        token_type: 'Bearer',
        expires_in: 900,
      },
    }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    const answer = await tool.exchange(
      '/api/v1/auth/token',
      'acc-1',
      'spd_cs_secret-value',
    )

    expect(answer).toEqual({
      status: 200,
      error: '',
      accessToken: 'access-1',
      refreshToken: 'refresh-1',
      expiresIn: 900,
    })
  })

  it('rejects a 200 token answer that carries no access_token', async () => {
    stub = await startStub(() => ({
      status: 200,
      headers: { 'Content-Type': 'application/json' },
      body: { token_type: 'Bearer', expires_in: 900 },
    }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    await expect(
      tool.exchange('/api/v1/auth/token', 'acc-1', 'spd_cs_secret-value'),
    ).rejects.toThrow(/answered no access token/)
  })

  it('rejects a 200 token answer that is not JSON', async () => {
    stub = await startStub(() => ({
      status: 200,
      headers: { 'Content-Type': 'text/html' },
      body: '<html><body>OK</body></html>',
    }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    await expect(
      tool.exchange('/api/v1/auth/token', 'acc-1', 'spd_cs_secret-value'),
    ).rejects.toThrow(/answered no JSON/)
  })

  it('returns an invalid_client answer as data', async () => {
    stub = await startStub(() => ({
      status: 401,
      headers: {
        'Content-Type': 'application/json',
        'WWW-Authenticate': 'Basic realm="authn-token"',
      },
      body: { error: 'invalid_client' },
    }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    const answer = await tool.exchange(
      '/api/v1/auth/token',
      'acc-1',
      'wrong-secret',
    )

    expect(answer).toEqual({ status: 401, error: 'invalid_client' })
    expect(answer.accessToken).toBeUndefined()
  })

  it('calls a path with an access token as the bearer credential', async () => {
    stub = await startStub(() => ({ status: 200, body: { ok: true } }))
    const tool = startServiceTool({ origin: stub.origin, tenant: 'acme' })

    const answer = await tool.callWithToken(
      '/api/v1/tenants/acme/profile',
      'access-1',
    )

    expect(answer).toEqual({ status: 200, problemType: '' })
    const request = stub.requests[0]
    if (request === undefined) throw new Error('the stub recorded no request')
    expect(request.method).toBe('GET')
    expect(request.path).toBe('/api/v1/tenants/acme/profile')
    expect(request.authorization).toBe('Bearer access-1')
    expect(request.tenant).toBe('acme')
  })
})

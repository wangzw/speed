import {
  createServer,
  request as httpRequest,
  type IncomingHttpHeaders,
  type IncomingMessage,
  type Server,
  type ServerResponse,
} from 'node:http'

import { afterEach, describe, expect, it } from 'vitest'

import {
  startMcpClient,
  type McpAuthorization,
  type McpClient,
} from './mcp-client'

interface TextResponse {
  readonly status: number
  readonly headers: IncomingHttpHeaders
  readonly body: string
}

interface RecordedRequest {
  readonly method: string
  readonly path: string
  readonly authorization: string | undefined
  readonly body: string
}

interface StubOptions {
  readonly challengeStatus?: number
  readonly protectedResource?: (origin: string) => string
  readonly authorizationServers?: (origin: string) => readonly string[]
  readonly serverMetadata?: (origin: string) => unknown
  readonly rpcError?: { readonly code: number; readonly message: string }
}

interface Stub {
  readonly origin: string
  readonly serverURL: string
  readonly requests: readonly RecordedRequest[]
  stop(): Promise<void>
}

function readBody(incoming: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = []
    incoming.on('data', (chunk: Buffer) => chunks.push(chunk))
    incoming.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')))
    incoming.on('error', reject)
  })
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

function messageField(message: unknown, name: string): unknown {
  if (typeof message !== 'object' || message === null) return undefined
  return (message as Record<string, unknown>)[name]
}

function toolResult(message: unknown): unknown {
  const method = messageField(message, 'method')
  if (method === 'initialize') {
    return {
      protocolVersion: '2025-06-18',
      capabilities: { tools: {} },
      serverInfo: { name: 'agent', version: '1' },
    }
  }
  if (method === 'tools/list') {
    return {
      tools: [
        {
          name: 'demo.context.get',
          description: 'Read the caller context',
          inputSchema: { type: 'object' },
        },
      ],
    }
  }
  if (method === 'tools/call') {
    const params = messageField(message, 'params')
    if (messageField(params, 'name') === 'denied') {
      return {
        isError: true,
        content: [
          {
            type: 'text',
            text: '{"type":"about:blank","title":"Forbidden","status":403}',
          },
        ],
      }
    }
    return {
      content: [
        {
          type: 'text',
          text: '{"tenant":"acme","account_id":"acc-1","attributes":{}}',
        },
      ],
      structuredContent: {
        tenant: 'acme',
        account_id: 'acc-1',
        attributes: {},
      },
    }
  }
  return null
}

async function startStub(options: StubOptions = {}): Promise<Stub> {
  const requests: RecordedRequest[] = []
  let origin = ''
  const server = createServer((incoming, response) => {
    void (async () => {
      const url = new URL(incoming.url ?? '/', 'http://127.0.0.1')
      const raw = incoming.method === 'POST' ? await readBody(incoming) : ''
      let message: unknown
      try {
        message = raw === '' ? undefined : (JSON.parse(raw) as unknown)
      } catch {
        message = undefined
      }
      requests.push({
        method: incoming.method ?? '',
        path: url.pathname,
        authorization: incoming.headers.authorization,
        body: raw,
      })

      if (url.pathname === '/mcp/agent' && incoming.method === 'POST') {
        if (incoming.headers.authorization === undefined) {
          const status = options.challengeStatus ?? 401
          writeJSON(response, status, {
            type: 'about:blank',
            title: 'Unauthorized',
            status,
          })
          return
        }
        if (options.rpcError !== undefined) {
          writeJSON(response, 200, {
            jsonrpc: '2.0',
            id: messageField(message, 'id') ?? null,
            error: options.rpcError,
          })
          return
        }
        writeJSON(response, 200, {
          jsonrpc: '2.0',
          id: messageField(message, 'id') ?? null,
          result: toolResult(message),
        })
        return
      }
      if (
        url.pathname === '/.well-known/oauth-protected-resource/mcp/agent' &&
        incoming.method === 'GET'
      ) {
        const servers = (options.authorizationServers ?? ((given: string) => [given]))(
          origin,
        )
        writeJSON(response, 200, {
          resource: (options.protectedResource ?? ((given: string) => given + '/mcp/agent'))(
            origin,
          ),
          authorization_servers: servers,
          bearer_methods_supported: ['header'],
        })
        return
      }
      if (
        url.pathname === '/.well-known/oauth-authorization-server' &&
        incoming.method === 'GET'
      ) {
        const document = options.serverMetadata?.(origin) ?? {
          issuer: origin,
          authorization_endpoint: origin + '/authorize',
          token_endpoint: origin + '/token',
        }
        writeJSON(response, 200, document)
        return
      }
      if (url.pathname === '/authorize' && incoming.method === 'GET') {
        const back = new URL(url.searchParams.get('redirect_uri') ?? '')
        back.searchParams.set('code', 'code-1')
        back.searchParams.set('state', url.searchParams.get('state') ?? '')
        back.searchParams.set('iss', origin)
        response.writeHead(303, { Location: back.toString() }).end()
        return
      }
      if (url.pathname === '/token' && incoming.method === 'POST') {
        writeJSON(response, 200, {
          access_token: 'access-1',
          token_type: 'Bearer',
          expires_in: 3600,
        })
        return
      }
      response.writeHead(404).end()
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
  origin = `http://127.0.0.1:${address.port}`
  return {
    origin,
    serverURL: origin + '/mcp/agent',
    requests,
    stop: () => stopServer(server),
  }
}

let client: McpClient | undefined
let stub: Stub | undefined

afterEach(async () => {
  await client?.dispose()
  client = undefined
  await stub?.stop()
  stub = undefined
})

async function authorize(started: McpClient): Promise<McpAuthorization> {
  const authorization = await started.discover()
  const waiting = authorization.waitForRedirect()
  const authorizeAnswer = await send(new URL(authorization.authorizationURL))
  expect(authorizeAnswer.status).toBe(303)
  const location = authorizeAnswer.headers.location
  if (typeof location !== 'string') {
    throw new Error('the authorization stub answered no location')
  }
  const callback = await send(new URL(location))
  expect(callback.status).toBe(200)
  await authorization.redeem(await waiting)
  return authorization
}

describe('the MCP client fixture', () => {
  it('discovers the authorization server from the 401 and calls a tool', async () => {
    stub = await startStub()
    client = await startMcpClient({ serverURL: stub.serverURL })

    const authorization = await authorize(client)
    const url = new URL(authorization.authorizationURL)
    expect(url.searchParams.get('client_id')).toBe('e2e-cli')
    expect(url.searchParams.get('resource')).toBe(stub.serverURL)
    expect(url.searchParams.get('redirect_uri')).toBe(authorization.redirectURI)
    expect(authorization.redirectURI).toMatch(
      /^http:\/\/127\.0\.0\.1:\d+\/callback$/,
    )
    expect(authorization.issuer).toBe(stub.origin)

    const tokenRequest = stub.requests.find(
      (record) => record.path === '/token',
    )
    expect(tokenRequest?.body).toContain(
      `resource=${encodeURIComponent(stub.serverURL)}`,
    )

    await client.initialize()
    const tools = await client.listTools()
    expect(tools.map((tool) => tool.name)).toEqual(['demo.context.get'])
    expect(tools[0]?.description).toBe('Read the caller context')

    const result = await client.callTool('demo.context.get')
    expect(result.isError).toBe(false)
    expect(result.text).toBe(
      '{"tenant":"acme","account_id":"acc-1","attributes":{}}',
    )
    expect(result.structuredContent).toEqual({
      tenant: 'acme',
      account_id: 'acc-1',
      attributes: {},
    })

    const denied = await client.callTool('denied')
    expect(denied.isError).toBe(true)
    expect(denied.text).toContain('"status":403')

    const authenticated = stub.requests.filter(
      (record) => record.path === '/mcp/agent' && record.authorization !== undefined,
    )
    expect(authenticated.length).toBeGreaterThan(0)
    for (const record of authenticated) {
      expect(record.authorization).toBe('Bearer access-1')
    }
  })

  it('refuses a server that answers a request without a credential', async () => {
    stub = await startStub({ challengeStatus: 200 })
    client = await startMcpClient({ serverURL: stub.serverURL })

    await expect(client.discover()).rejects.toThrow(/401/)
  })

  it('refuses protected resource metadata that names no authorization server', async () => {
    stub = await startStub({ authorizationServers: () => [] })
    client = await startMcpClient({ serverURL: stub.serverURL })

    await expect(client.discover()).rejects.toThrow(
      /names no authorization server/,
    )
  })

  it('refuses protected resource metadata that names another resource', async () => {
    stub = await startStub({
      protectedResource: (origin) => origin + '/mcp/other',
    })
    client = await startMcpClient({ serverURL: stub.serverURL })

    await expect(client.discover()).rejects.toThrow(/not the server/)
  })

  it('refuses authorization server metadata that names another issuer', async () => {
    stub = await startStub({
      serverMetadata: (origin) => ({
        issuer: origin + '/another-issuer',
        authorization_endpoint: origin + '/authorize',
        token_endpoint: origin + '/token',
      }),
    })
    client = await startMcpClient({ serverURL: stub.serverURL })

    await expect(client.discover()).rejects.toThrow(/names issuer/)
  })

  it('refuses authorization server metadata on another origin', async () => {
    stub = await startStub({
      serverMetadata: (origin) => ({
        issuer: origin,
        authorization_endpoint: 'https://elsewhere.test/authorize',
        token_endpoint: 'https://elsewhere.test/token',
      }),
    })
    client = await startMcpClient({ serverURL: stub.serverURL })

    await expect(client.discover()).rejects.toThrow(
      /not on the metadata's origin/,
    )
  })

  it('reports a JSON-RPC error envelope', async () => {
    stub = await startStub({ rpcError: { code: -32601, message: 'unknown method' } })
    client = await startMcpClient({ serverURL: stub.serverURL })
    await authorize(client)

    await expect(client.initialize()).rejects.toThrow(/-32601 unknown method/)
  })
})

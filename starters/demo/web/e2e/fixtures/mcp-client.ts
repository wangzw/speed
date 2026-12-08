import {
  request as httpRequest,
  type IncomingHttpHeaders,
  type IncomingMessage,
} from 'node:http'
import { request as httpsRequest } from 'node:https'

import {
  startOAuthClient,
  type OAuthCallback,
  type OAuthClient,
  type OAuthTokens,
} from './oauth-client'

// The deployment registers this client; an agent given only the endpoint
// address has no other identifier to present.
export const registeredClientID = 'e2e-cli'

const protectedResourceWellKnown = '/.well-known/oauth-protected-resource'

const authorizationServerWellKnown = '/.well-known/oauth-authorization-server'

export interface McpClientOptions {
  readonly serverURL: string
  readonly clientID?: string
  readonly redirectPath?: string
}

export interface McpAuthorization {
  readonly resource: string
  readonly issuer: string
  readonly authorizationURL: string
  readonly redirectURI: string
  waitForRedirect(): Promise<OAuthCallback>
  redeem(callback: OAuthCallback): Promise<OAuthTokens>
}

export interface McpTool {
  readonly name: string
  readonly description?: string
  readonly inputSchema: unknown
}

export interface McpToolCall {
  readonly isError: boolean
  readonly text: string
  readonly structuredContent: unknown
}

export interface McpClient {
  readonly serverURL: string
  discover(): Promise<McpAuthorization>
  initialize(): Promise<void>
  listTools(): Promise<readonly McpTool[]>
  callTool(
    name: string,
    args?: Readonly<Record<string, unknown>>,
  ): Promise<McpToolCall>
  dispose(): Promise<void>
}

interface Answer {
  readonly status: number
  readonly headers: IncomingHttpHeaders
  readonly body: string
}

function sendRequest(
  url: URL,
  init: {
    readonly method: string
    readonly headers: Readonly<Record<string, string>>
    readonly body?: string
  },
): Promise<Answer> {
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

function getDocument(url: URL): Promise<Answer> {
  return sendRequest(url, {
    method: 'GET',
    headers: { Accept: 'application/json' },
  })
}

function postMessage(
  url: string,
  message: unknown,
  token?: string,
): Promise<Answer> {
  const body = JSON.stringify(message)
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    Accept: 'application/json, text/event-stream',
    'Content-Length': String(Buffer.byteLength(body)),
  }
  if (token !== undefined && token !== '') {
    headers.Authorization = `Bearer ${token}`
  }
  return sendRequest(new URL(url), { method: 'POST', headers, body })
}

function parseObject(body: string, what: string): Record<string, unknown> {
  let parsed: unknown
  try {
    parsed = JSON.parse(body) as unknown
  } catch {
    throw new Error(`${what} answered no JSON: ${body}`)
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    throw new Error(`${what} answered no JSON object: ${body}`)
  }
  return parsed as Record<string, unknown>
}

function stringField(
  document: Record<string, unknown>,
  name: string,
  what: string,
): string {
  const value = document[name]
  if (typeof value !== 'string' || value === '') {
    throw new Error(`${what} names no ${name}: ${JSON.stringify(document)}`)
  }
  return value
}

function trimTrailingSlash(value: string): string {
  return value.replace(/\/+$/, '')
}

// protectedResourceMetadataURL derives the RFC 9728 address of the server's
// metadata from the server URL alone.
export function protectedResourceMetadataURL(serverURL: string): string {
  const url = new URL(serverURL)
  const path = url.pathname === '/' ? '' : url.pathname
  return `${url.origin}${protectedResourceWellKnown}${path}`
}

// authorizationServerMetadataURL derives the RFC 8414 address of an issuer's
// metadata, with the issuer's path appended.
export function authorizationServerMetadataURL(issuer: string): string {
  const url = new URL(issuer)
  const path = trimTrailingSlash(url.pathname)
  return `${url.origin}${authorizationServerWellKnown}${path}`
}

function initializeMessage(id: number): Record<string, unknown> {
  return {
    jsonrpc: '2.0',
    id,
    method: 'initialize',
    params: {
      protocolVersion: '2025-06-18',
      capabilities: {},
      clientInfo: { name: 'e2e-mcp-client', version: '1' },
    },
  }
}

interface Envelope {
  readonly result: unknown
}

function envelopeOf(answer: Answer): Envelope {
  if (answer.status !== 200) {
    throw new Error(
      `the MCP endpoint answered ${answer.status}: ${answer.body}`,
    )
  }
  const document = parseObject(answer.body, 'the MCP endpoint')
  if (document.jsonrpc !== '2.0') {
    throw new Error(`the MCP answer is not JSON-RPC: ${answer.body}`)
  }
  const error = document.error
  if (error !== undefined) {
    const failure =
      typeof error === 'object' && error !== null
        ? (error as Record<string, unknown>)
        : {}
    const code = typeof failure.code === 'number' ? failure.code : 0
    const message =
      typeof failure.message === 'string' ? failure.message : answer.body
    throw new Error(`the MCP endpoint refused the call: ${code} ${message}`)
  }
  return { result: document.result }
}

export async function startMcpClient(
  options: McpClientOptions,
): Promise<McpClient> {
  const clientID = options.clientID ?? registeredClientID
  let oauth: OAuthClient | undefined
  let accessToken: string | undefined
  let disposed = false
  let nextID = 1

  function token(): string {
    if (accessToken === undefined) {
      throw new Error('the MCP client holds no access token')
    }
    return accessToken
  }

  async function call(method: string, params: unknown): Promise<unknown> {
    const answer = await postMessage(
      options.serverURL,
      { jsonrpc: '2.0', id: nextID, method, params },
      token(),
    )
    nextID += 1
    return envelopeOf(answer).result
  }

  return {
    serverURL: options.serverURL,
    async discover(): Promise<McpAuthorization> {
      if (disposed) {
        throw new Error('the MCP client was disposed')
      }
      if (oauth !== undefined) {
        await oauth.dispose()
        oauth = undefined
      }
      const challenge = await postMessage(
        options.serverURL,
        initializeMessage(0),
      )
      if (challenge.status !== 401) {
        throw new Error(
          `the MCP endpoint answered ${challenge.status} to a request without a ` +
            'credential, want the gateway\'s 401',
        )
      }

      const resourceAnswer = await getDocument(
        new URL(protectedResourceMetadataURL(options.serverURL)),
      )
      if (resourceAnswer.status !== 200) {
        throw new Error(
          `the protected resource metadata answered ${resourceAnswer.status}: ` +
            resourceAnswer.body,
        )
      }
      const resource = parseObject(
        resourceAnswer.body,
        'the protected resource metadata',
      )
      const declaredResource = stringField(
        resource,
        'resource',
        'the protected resource metadata',
      )
      if (
        trimTrailingSlash(declaredResource) !==
        trimTrailingSlash(options.serverURL)
      ) {
        throw new Error(
          `the protected resource metadata names ${declaredResource}, not the ` +
            `server ${options.serverURL}`,
        )
      }
      const servers = resource.authorization_servers
      if (
        !Array.isArray(servers) ||
        servers.length === 0 ||
        servers.some((server) => typeof server !== 'string' || server === '')
      ) {
        throw new Error(
          'the protected resource metadata names no authorization server',
        )
      }
      const [issuer] = servers as readonly string[]
      if (typeof issuer !== 'string' || issuer === '') {
        throw new Error(
          'the protected resource metadata names no authorization server',
        )
      }
      const issuerURL = new URL(issuer)

      const serverAnswer = await getDocument(
        new URL(authorizationServerMetadataURL(issuer)),
      )
      if (serverAnswer.status !== 200) {
        throw new Error(
          `the authorization server metadata answered ${serverAnswer.status}: ` +
            serverAnswer.body,
        )
      }
      const server = parseObject(
        serverAnswer.body,
        'the authorization server metadata',
      )
      const declaredIssuer = stringField(
        server,
        'issuer',
        'the authorization server metadata',
      )
      if (trimTrailingSlash(declaredIssuer) !== trimTrailingSlash(issuer)) {
        throw new Error(
          `the authorization server metadata names issuer ${declaredIssuer}, ` +
            `want ${issuer}`,
        )
      }
      const authorizationEndpoint = stringField(
        server,
        'authorization_endpoint',
        'the authorization server metadata',
      )
      const tokenEndpoint = stringField(
        server,
        'token_endpoint',
        'the authorization server metadata',
      )
      for (const [name, endpoint] of [
        ['authorization_endpoint', authorizationEndpoint],
        ['token_endpoint', tokenEndpoint],
      ] as const) {
        const target = new URL(endpoint)
        if (target.origin !== issuerURL.origin) {
          throw new Error(
            `the authorization server metadata's ${name} ${endpoint} is not ` +
              `on the metadata's origin ${issuerURL.origin}`,
          )
        }
      }

      oauth = await startOAuthClient({
        issuer,
        authorizationEndpoint,
        tokenEndpoint,
        clientID,
        redirectPath: options.redirectPath,
      })
      const started = oauth
      const authorizationURL = started.authorizationURL({
        resource: options.serverURL,
      })
      return {
        resource: options.serverURL,
        issuer,
        authorizationURL,
        redirectURI: started.redirectURI,
        waitForRedirect: () => started.waitForRedirect(),
        redeem: async (callback) => {
          const tokens = await started.redeem(callback, {
            resource: options.serverURL,
          })
          accessToken = tokens.accessToken
          return tokens
        },
      }
    },
    async initialize(): Promise<void> {
      await call('initialize', initializeMessage(nextID).params)
    },
    async listTools(): Promise<readonly McpTool[]> {
      const result = await call('tools/list', {})
      if (typeof result !== 'object' || result === null) {
        throw new Error('the tools/list result is not an object')
      }
      const tools = (result as Record<string, unknown>).tools
      if (!Array.isArray(tools)) {
        throw new Error('the tools/list result names no tools')
      }
      return tools.map((entry, index): McpTool => {
        if (typeof entry !== 'object' || entry === null) {
          throw new Error(`tool ${index} is not an object`)
        }
        const tool = entry as Record<string, unknown>
        if (typeof tool.name !== 'string' || tool.name === '') {
          throw new Error(`tool ${index} names no tool`)
        }
        return {
          name: tool.name,
          ...(typeof tool.description === 'string'
            ? { description: tool.description }
            : {}),
          inputSchema: tool.inputSchema,
        }
      })
    },
    async callTool(
      name: string,
      args?: Readonly<Record<string, unknown>>,
    ): Promise<McpToolCall> {
      const result = await call('tools/call', {
        name,
        arguments: args ?? {},
      })
      if (typeof result !== 'object' || result === null) {
        throw new Error('the tools/call result is not an object')
      }
      const callResult = result as Record<string, unknown>
      const content = callResult.content
      let text = ''
      if (Array.isArray(content)) {
        for (const entry of content) {
          if (typeof entry !== 'object' || entry === null) continue
          const item = entry as Record<string, unknown>
          if (item.type === 'text' && typeof item.text === 'string') {
            text = item.text
            break
          }
        }
      }
      return {
        isError: callResult.isError === true,
        text,
        structuredContent: callResult.structuredContent,
      }
    },
    async dispose(): Promise<void> {
      if (disposed) return
      disposed = true
      await oauth?.dispose()
      oauth = undefined
    },
  }
}

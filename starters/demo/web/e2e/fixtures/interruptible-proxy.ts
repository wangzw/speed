/**
 * An HTTP forward proxy for plain http on loopback whose connections a test
 * can end and whose new requests it can hold until restored.
 */
import {
  Agent,
  createServer,
  request as httpRequest,
  type ClientRequest,
  type IncomingMessage,
  type ServerResponse,
} from 'node:http'
import type { Socket } from 'node:net'

import { scaledTimeout } from './time-scale'

const SOCKET_CLOSE_TIMEOUT_MS = scaledTimeout(5_000)

const HOP_BY_HOP_HEADERS = new Set([
  'connection',
  'keep-alive',
  'proxy-authenticate',
  'proxy-authorization',
  'proxy-connection',
  'te',
  'trailer',
  'trailers',
  'transfer-encoding',
  'upgrade',
])

export interface InterruptibleProxy {
  /** The proxy's address, `http://127.0.0.1:<port>`, for `browser.newContext({ proxy: { server } })`. */
  readonly server: string
  /** End every connection through the proxy and hold the requests that arrive until `restore`. */
  interrupt(): void
  /** Forward the held requests and every request after them. */
  restore(): void
  /**
   * Close the proxy and end every connection; resolves once no socket remains.
   * Later calls return the same promise. Rejects with the server's error if the
   * server failed, or if a socket does not close within the timeout.
   */
  stop(): Promise<void>
  /**
   * Resolves once the proxy is holding exactly `count` requests. A request
   * held while interrupted leaves the count when the proxy forwards it or
   * once it has seen the held request's client go away.
   */
  waitForHeldRequests(count: number): Promise<void>
}

interface Target {
  readonly port: number
  readonly path: string
}

interface ProxiedRequest {
  readonly incoming: IncomingMessage
  readonly response: ServerResponse
  readonly socket: Socket
  readonly target: Target
  forwarded: boolean
  dropped: boolean
  upstream?: ClientRequest
}

function ignore(): void {}

function targetOf(requestURL: string): Target | undefined {
  let url: URL
  try {
    url = new URL(requestURL)
  } catch {
    return undefined
  }
  if (url.protocol !== 'http:') return undefined
  const port = url.port === '' ? 80 : Number(url.port)
  if (!Number.isInteger(port) || port <= 0) return undefined
  const path = `${url.pathname}${url.search}`
  return { port, path: path === '' ? '/' : path }
}

function connectionTokens(rawHeaders: readonly string[]): Set<string> {
  const tokens = new Set<string>()
  for (let index = 0; index + 1 < rawHeaders.length; index += 2) {
    if ((rawHeaders[index] ?? '').toLowerCase() !== 'connection') continue
    for (const token of (rawHeaders[index + 1] ?? '').split(',')) {
      const name = token.trim().toLowerCase()
      if (name !== '') tokens.add(name)
    }
  }
  return tokens
}

function endToEndHeaders(rawHeaders: readonly string[]): string[] {
  const listed = connectionTokens(rawHeaders)
  const headers: string[] = []
  for (let index = 0; index + 1 < rawHeaders.length; index += 2) {
    const name = rawHeaders[index]
    const value = rawHeaders[index + 1]
    if (name === undefined || value === undefined) continue
    const lower = name.toLowerCase()
    if (HOP_BY_HOP_HEADERS.has(lower) || listed.has(lower)) continue
    headers.push(name, value)
  }
  return headers
}

function closeWithBound(socket: Socket, what: string): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(
        new Error(`${what} did not close within ${SOCKET_CLOSE_TIMEOUT_MS}ms`),
      )
    }, SOCKET_CLOSE_TIMEOUT_MS)
    socket.once('close', () => {
      clearTimeout(timer)
      resolve()
    })
    socket.destroy()
  })
}

/**
 * Start the proxy. Each request goes to `127.0.0.1` on the port its absolute
 * URL names, in origin form, with its method, end-to-end headers and body
 * unchanged; the answer streams back as it arrives. An `Expect` header is
 * forwarded to the server and a `100 Continue` from it is relayed; the proxy
 * never writes an answer of its own, and an unreachable server closes the
 * waiting connection. Rejects if the server cannot listen on a loopback port
 * or does not bind a TCP address.
 */
export async function startInterruptibleProxy(): Promise<InterruptibleProxy> {
  const clientSockets = new Set<Socket>()
  const upstreamSockets = new Set<Socket>()
  const upstreamRequests = new Set<ClientRequest>()
  const held: ProxiedRequest[] = []
  const heldWaiters: Array<{
    readonly count: number
    readonly resolve: () => void
  }> = []
  const upstreamAgent = new Agent({ keepAlive: false })
  let interrupted = false
  let stopping = false
  let stopPromise: Promise<void> | undefined
  let failure: Error | undefined

  const notifyHeld = (): void => {
    for (let index = heldWaiters.length - 1; index >= 0; index -= 1) {
      const waiter = heldWaiters[index]
      if (waiter === undefined || waiter.count !== held.length) continue
      heldWaiters.splice(index, 1)
      waiter.resolve()
    }
  }

  const removeHeld = (entry: ProxiedRequest): void => {
    const at = held.indexOf(entry)
    if (at === -1) return
    held.splice(at, 1)
    notifyHeld()
  }

  const trackUpstreamSocket = (socket: Socket): void => {
    upstreamSockets.add(socket)
    socket.on('error', ignore)
    socket.once('close', () => {
      upstreamSockets.delete(socket)
    })
    if (interrupted || stopping) socket.destroy()
  }

  const forward = (entry: ProxiedRequest): void => {
    entry.forwarded = true
    const { incoming, response, socket, target } = entry
    if (
      entry.dropped ||
      stopping ||
      socket.destroyed ||
      response.destroyed
    ) {
      entry.dropped = true
      return
    }
    const upstream = httpRequest({
      host: '127.0.0.1',
      port: target.port,
      method: incoming.method ?? 'GET',
      path: target.path,
      headers: endToEndHeaders(incoming.rawHeaders),
      agent: upstreamAgent,
    })
    entry.upstream = upstream
    upstreamRequests.add(upstream)
    let settled = false
    const fail = (): void => {
      if (settled) return
      settled = true
      response.destroy()
      socket.destroy()
      upstream.destroy()
    }

    upstream.on('socket', trackUpstreamSocket)
    upstream.once('close', () => {
      upstreamRequests.delete(upstream)
    })
    upstream.on('error', fail)
    upstream.on('continue', () => {
      if (settled || response.destroyed || response.headersSent) return
      try {
        response.writeContinue()
      } catch {
        fail()
      }
    })
    upstream.on('response', (upstreamResponse) => {
      upstreamResponse.on('error', fail)
      upstreamResponse.on('aborted', fail)
      upstreamResponse.on('close', () => {
        if (!upstreamResponse.complete) fail()
      })
      if (upstreamResponse.statusCode === undefined) {
        upstreamResponse.resume()
        fail()
        return
      }
      try {
        response.writeHead(
          upstreamResponse.statusCode,
          upstreamResponse.statusMessage,
          endToEndHeaders(upstreamResponse.rawHeaders),
        )
        response.flushHeaders()
      } catch {
        fail()
        return
      }
      upstreamResponse.pipe(response)
    })
    response.once('close', () => {
      settled = true
      upstreamRequests.delete(upstream)
    })
    incoming.on('error', () => {
      upstream.destroy()
    })
    incoming.once('aborted', () => {
      upstream.destroy()
    })
    try {
      upstream.flushHeaders()
    } catch {
      fail()
      return
    }
    if (incoming.readableEnded) {
      upstream.end()
    } else {
      incoming.pipe(upstream)
    }
  }

  const handleRequest = (
    incoming: IncomingMessage,
    response: ServerResponse,
  ): void => {
    incoming.on('error', ignore)
    response.on('error', ignore)
    const socket = incoming.socket
    if (stopping) {
      socket.destroy()
      return
    }
    const target = targetOf(incoming.url ?? '')
    if (target === undefined) {
      response.destroy()
      socket.destroy()
      return
    }
    const entry: ProxiedRequest = {
      incoming,
      response,
      socket,
      target,
      forwarded: false,
      dropped: false,
    }
    const onClientGone = (): void => {
      entry.dropped = true
      removeHeld(entry)
      entry.upstream?.destroy()
    }
    socket.once('close', onClientGone)
    response.once('close', () => {
      socket.off('close', onClientGone)
      if (!entry.forwarded) {
        entry.dropped = true
        removeHeld(entry)
      }
    })
    if (interrupted) {
      held.push(entry)
      notifyHeld()
      return
    }
    try {
      forward(entry)
    } catch {
      entry.dropped = true
      response.destroy()
      socket.destroy()
    }
  }

  const server = createServer(handleRequest)
  // Without checkContinue Node writes 100 Continue itself and then emits request; without
  // checkExpectation it answers 417 and never emits request.
  server.on('checkContinue', handleRequest)
  server.on('checkExpectation', handleRequest)
  server.on('connection', (socket) => {
    clientSockets.add(socket)
    socket.on('error', ignore)
    socket.once('close', () => {
      clientSockets.delete(socket)
    })
    if (stopping) socket.destroy()
  })
  server.on('clientError', (_error, socket) => {
    socket.destroy()
  })
  server.on('error', (error) => {
    failure = failure ?? error
  })

  try {
    await new Promise<void>((resolve, reject) => {
      const onError = (error: Error): void => {
        server.off('listening', onListening)
        reject(error)
      }
      const onListening = (): void => {
        server.off('error', onError)
        resolve()
      }
      server.once('error', onError)
      server.once('listening', onListening)
      server.listen(0, '127.0.0.1')
    })
  } catch (error) {
    upstreamAgent.destroy()
    if (server.listening) server.close()
    throw error
  }
  const bound = server.address()
  if (bound === null || typeof bound === 'string') {
    upstreamAgent.destroy()
    if (server.listening) server.close()
    throw new Error('the interruptible proxy did not bind a TCP address')
  }

  const closeServer = (): Promise<void> => {
    if (!server.listening) return Promise.resolve()
    return new Promise<void>((resolve) => {
      server.close(() => resolve())
    })
  }

  const drainSockets = async (): Promise<void> => {
    for (;;) {
      const sockets = [...clientSockets, ...upstreamSockets]
      if (sockets.length === 0) return
      await Promise.all(
        sockets.map((socket) =>
          closeWithBound(socket, 'a socket through the interruptible proxy'),
        ),
      )
    }
  }

  return {
    server: `http://127.0.0.1:${bound.port}`,
    interrupt(): void {
      if (stopping) return
      interrupted = true
      for (const entry of held.splice(0)) entry.dropped = true
      notifyHeld()
      for (const upstream of upstreamRequests) upstream.destroy()
      for (const socket of clientSockets) socket.destroy()
      for (const socket of upstreamSockets) socket.destroy()
    },
    restore(): void {
      if (stopping) return
      interrupted = false
      const pending = held.splice(0)
      notifyHeld()
      for (const entry of pending) {
        if (entry.dropped) continue
        try {
          forward(entry)
        } catch {
          entry.dropped = true
          entry.response.destroy()
          entry.socket.destroy()
        }
      }
    },
    stop(): Promise<void> {
      if (stopPromise !== undefined) return stopPromise
      stopPromise = (async () => {
        stopping = true
        interrupted = true
        for (const entry of held.splice(0)) entry.dropped = true
        notifyHeld()
        for (const upstream of upstreamRequests) upstream.destroy()
        upstreamAgent.destroy()
        for (const socket of clientSockets) socket.destroy()
        for (const socket of upstreamSockets) socket.destroy()
        await closeServer()
        await drainSockets()
        if (failure !== undefined) throw failure
      })()
      return stopPromise
    },
    waitForHeldRequests(count: number): Promise<void> {
      if (held.length === count) return Promise.resolve()
      return new Promise<void>((resolve) => {
        heldWaiters.push({ count, resolve })
      })
    },
  }
}

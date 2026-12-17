import {
  Agent,
  createServer,
  request as httpRequest,
  type ClientRequest,
  type IncomingHttpHeaders,
  type IncomingMessage,
  type Server as HttpServer,
  type ServerResponse,
} from 'node:http'
import { connect, type Socket } from 'node:net'

import { afterEach, describe, expect, it } from 'vitest'

import {
  startInterruptibleProxy,
  type InterruptibleProxy,
} from './interruptible-proxy'
import { freePorts } from './loopback'
import { scaledTimeout } from './time-scale'

const WAIT_TIMEOUT_MS = scaledTimeout(10_000)

const clientAgent = new Agent({ keepAlive: false })

const proxies: InterruptibleProxy[] = []

const servers: HttpServer[] = []

const requests: ClientRequest[] = []

const sockets: Socket[] = []

function within<T>(promise: Promise<T>, what: string): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(new Error(`timed out waiting for ${what}`))
    }, WAIT_TIMEOUT_MS)
    promise.then(
      (value) => {
        clearTimeout(timer)
        resolve(value)
      },
      (error: unknown) => {
        clearTimeout(timer)
        reject(error instanceof Error ? error : new Error(String(error)))
      },
    )
  })
}

function closeServer(server: HttpServer): Promise<void> {
  server.closeAllConnections()
  if (!server.listening) return Promise.resolve()
  return new Promise((resolve) => {
    server.close(() => resolve())
  })
}

afterEach(async () => {
  for (const outgoing of requests.splice(0)) outgoing.destroy()
  for (const socket of sockets.splice(0)) socket.destroy()
  for (const proxy of proxies.splice(0)) await proxy.stop()
  await Promise.all(servers.splice(0).map((server) => closeServer(server)))
})

async function startServer(
  handler: (incoming: IncomingMessage, response: ServerResponse) => void,
): Promise<{ readonly server: HttpServer; readonly port: number }> {
  const server = createServer(handler)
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
  servers.push(server)
  const address = server.address()
  if (address === null || typeof address === 'string') {
    throw new Error('the test server did not bind a TCP address')
  }
  return { server, port: address.port }
}

async function startProxy(): Promise<InterruptibleProxy> {
  const proxy = await startInterruptibleProxy()
  proxies.push(proxy)
  return proxy
}

interface OpenedRequest {
  readonly outgoing: ClientRequest
  readonly response: Promise<IncomingMessage>
}

function openThroughProxy(
  proxyServer: string,
  target: URL,
  options: {
    readonly method?: string
    readonly headers?: Readonly<Record<string, string>>
    readonly body?: string
  } = {},
): OpenedRequest {
  const proxy = new URL(proxyServer)
  const outgoing = httpRequest({
    host: proxy.hostname,
    port: Number(proxy.port),
    method: options.method ?? 'GET',
    path: target.href,
    headers: { Host: target.host, ...(options.headers ?? {}) },
    agent: clientAgent,
  })
  requests.push(outgoing)
  const response = new Promise<IncomingMessage>((resolve, reject) => {
    outgoing.once('response', (answer) => {
      answer.on('error', () => undefined)
      resolve(answer)
    })
    outgoing.once('error', reject)
  })
  void response.catch(() => undefined)
  outgoing.end(options.body)
  return { outgoing, response }
}

interface ExpectingRequest {
  readonly outgoing: ClientRequest
  readonly response: Promise<IncomingMessage>
  readonly continues: () => number
}

function openWithExpectation(
  proxyServer: string,
  target: URL,
  body: string,
  expect = '100-continue',
): ExpectingRequest {
  const proxy = new URL(proxyServer)
  const outgoing = httpRequest({
    host: proxy.hostname,
    port: Number(proxy.port),
    method: 'POST',
    path: target.href,
    headers: {
      Host: target.host,
      Expect: expect,
      'Content-Type': 'text/plain',
    },
    agent: clientAgent,
  })
  requests.push(outgoing)
  let continueCount = 0
  outgoing.on('continue', () => {
    continueCount += 1
    if (continueCount === 1) outgoing.end(body)
  })
  const response = new Promise<IncomingMessage>((resolve, reject) => {
    outgoing.once('response', (answer) => {
      answer.on('error', () => undefined)
      resolve(answer)
    })
    outgoing.once('error', reject)
  })
  void response.catch(() => undefined)
  outgoing.flushHeaders()
  return { outgoing, response, continues: () => continueCount }
}

async function readBody(response: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = []
  for await (const chunk of response) {
    chunks.push(typeof chunk === 'string' ? Buffer.from(chunk) : chunk)
  }
  return Buffer.concat(chunks).toString('utf8')
}

function written(outgoing: ClientRequest): Promise<void> {
  if (outgoing.writableFinished) return Promise.resolve()
  return new Promise((resolve) => {
    outgoing.once('finish', resolve)
  })
}

describe('the interruptible proxy', () => {
  it('passes a request and its answer with method, headers and body', async () => {
    const seen: Array<{
      readonly method?: string
      readonly url?: string
      readonly headers: IncomingHttpHeaders
      readonly body: string
    }> = []
    const { port } = await startServer((incoming, response) => {
      const chunks: Buffer[] = []
      incoming.on('data', (chunk: Buffer) => chunks.push(chunk))
      incoming.on('end', () => {
        seen.push({
          method: incoming.method,
          url: incoming.url,
          headers: incoming.headers,
          body: Buffer.concat(chunks).toString('utf8'),
        })
        response.writeHead(201, 'Created', [
          'Content-Type',
          'application/json',
          'X-Answer',
          'yes',
          'X-Kept',
          'also',
          'Connection',
          'X-Response-Hop',
          'X-Response-Hop',
          'secret',
        ])
        response.end(JSON.stringify({ accepted: true }))
      })
    })
    const proxy = await startProxy()
    const opened = openThroughProxy(
      proxy.server,
      new URL(`http://localhost:${port}/echo?q=1`),
      {
        method: 'POST',
        headers: {
          'Content-Type': 'text/plain',
          'X-Request-Header': 'kept',
          'Proxy-Connection': 'keep-alive',
          'Keep-Alive': 'timeout=5',
          TE: 'trailers',
          Connection: 'keep-alive, X-Request-Hop',
          'X-Request-Hop': 'secret',
        },
        body: 'request body',
      },
    )

    const answer = await within(opened.response, 'the proxied answer')
    expect(answer.statusCode).toBe(201)
    expect(answer.statusMessage).toBe('Created')
    expect(answer.headers['content-type']).toBe('application/json')
    expect(answer.headers['x-answer']).toBe('yes')
    expect(answer.headers['x-kept']).toBe('also')
    expect(answer.headers['x-response-hop']).toBeUndefined()
    expect(await within(readBody(answer), 'the answer body')).toBe(
      JSON.stringify({ accepted: true }),
    )

    expect(seen).toHaveLength(1)
    const first = seen[0]
    if (first === undefined) throw new Error('the server saw no request')
    expect(first.method).toBe('POST')
    expect(first.url).toBe('/echo?q=1')
    expect(first.body).toBe('request body')
    expect(first.headers.host).toBe(`localhost:${port}`)
    expect(first.headers['x-request-header']).toBe('kept')
    expect(first.headers['content-type']).toBe('text/plain')
    expect(first.headers['proxy-connection']).toBeUndefined()
    expect(first.headers['keep-alive']).toBeUndefined()
    expect(first.headers.te).toBeUndefined()
    expect(first.headers['x-request-hop']).toBeUndefined()
    expect(first.headers.connection ?? '').not.toContain('X-Request-Hop')
    expect(first.headers.connection ?? '').not.toContain('keep-alive')
  })

  it('forwards Expect: 100-continue and relays only the answer the server gives', async () => {
    const seen: Array<{
      readonly url?: string
      readonly expect?: string
      readonly body: string
    }> = []
    const { server, port } = await startServer((_incoming, response) => {
      response.writeHead(500, 'Unexpected')
      response.end('the request event ran for an expectation')
    })
    server.on('checkContinue', (incoming, response) => {
      if (incoming.url === '/refused') {
        seen.push({
          url: incoming.url,
          expect: incoming.headers.expect,
          body: '',
        })
        response.writeHead(417, 'Expectation Failed', {
          'Content-Type': 'text/plain',
        })
        response.end('refused')
        return
      }
      response.writeContinue()
      const chunks: Buffer[] = []
      incoming.on('data', (chunk: Buffer) => chunks.push(chunk))
      incoming.on('end', () => {
        const body = Buffer.concat(chunks).toString('utf8')
        seen.push({
          url: incoming.url,
          expect: incoming.headers.expect,
          body,
        })
        response.writeHead(200, { 'Content-Type': 'text/plain' })
        response.end(`accepted ${body}`)
      })
    })
    const proxy = await startProxy()

    const accepted = openWithExpectation(
      proxy.server,
      new URL(`http://localhost:${port}/accepted`),
      'expected body',
    )
    const acceptedAnswer = await within(accepted.response, 'the accepted answer')
    expect(accepted.continues()).toBe(1)
    expect(acceptedAnswer.statusCode).toBe(200)
    expect(
      await within(readBody(acceptedAnswer), 'the accepted answer body'),
    ).toBe('accepted expected body')

    const refused = openWithExpectation(
      proxy.server,
      new URL(`http://localhost:${port}/refused`),
      'refused body',
    )
    const refusedAnswer = await within(refused.response, 'the refused answer')
    expect(refused.continues()).toBe(0)
    expect(refusedAnswer.statusCode).toBe(417)
    expect(refusedAnswer.statusMessage).toBe('Expectation Failed')
    expect(await within(readBody(refusedAnswer), 'the refused answer body')).toBe(
      'refused',
    )
    expect(seen).toEqual([
      { url: '/accepted', expect: '100-continue', body: 'expected body' },
      { url: '/refused', expect: '100-continue', body: '' },
    ])
  })

  it('forwards an Expect value other than 100-continue and relays the server 100', async () => {
    const seen: Array<{ readonly expect?: string; readonly body: string }> = []
    const { server, port } = await startServer((_incoming, response) => {
      response.writeHead(500, 'Unexpected')
      response.end('the request event ran for an expectation')
    })
    server.on('checkExpectation', (incoming, response) => {
      response.writeContinue()
      const chunks: Buffer[] = []
      incoming.on('data', (chunk: Buffer) => chunks.push(chunk))
      incoming.on('end', () => {
        const body = Buffer.concat(chunks).toString('utf8')
        seen.push({ expect: incoming.headers.expect, body })
        response.writeHead(200, { 'Content-Type': 'text/plain' })
        response.end(`accepted ${body}`)
      })
    })
    const proxy = await startProxy()
    const opened = openWithExpectation(
      proxy.server,
      new URL(`http://localhost:${port}/custom-expectation`),
      'custom expectation body',
      'x-custom-expectation',
    )
    const answer = await within(
      opened.response,
      'the custom expectation answer',
    )
    expect(opened.continues()).toBe(1)
    expect(answer.statusCode).toBe(200)
    expect(
      await within(readBody(answer), 'the custom expectation answer body'),
    ).toBe('accepted custom expectation body')
    expect(seen).toEqual([
      { expect: 'x-custom-expectation', body: 'custom expectation body' },
    ])
  })

  it('holds an Expect request while interrupted and forwards its expectation after restore', async () => {
    const seen: Array<{ readonly expect?: string; readonly body: string }> = []
    const { server, port } = await startServer((_incoming, response) => {
      response.writeHead(500, 'Unexpected')
      response.end('the request event ran for an expectation')
    })
    server.on('checkContinue', (incoming, response) => {
      response.writeContinue()
      const chunks: Buffer[] = []
      incoming.on('data', (chunk: Buffer) => chunks.push(chunk))
      incoming.on('end', () => {
        const body = Buffer.concat(chunks).toString('utf8')
        seen.push({ expect: incoming.headers.expect, body })
        response.writeHead(200, { 'Content-Type': 'text/plain' })
        response.end(`accepted ${body}`)
      })
    })
    const proxy = await startProxy()
    proxy.interrupt()
    const opened = openWithExpectation(
      proxy.server,
      new URL(`http://localhost:${port}/held`),
      'held expectation body',
    )
    let settled = false
    void opened.response.then(
      () => {
        settled = true
      },
      () => {
        settled = true
      },
    )
    await within(
      proxy.waitForHeldRequests(1),
      'the proxy to hold the expectation request',
    )
    expect(opened.continues()).toBe(0)
    expect(settled).toBe(false)
    expect(seen).toHaveLength(0)

    proxy.restore()
    const response = await within(
      opened.response,
      'the held expectation answer',
    )
    expect(opened.continues()).toBe(1)
    expect(response.statusCode).toBe(200)
    expect(
      await within(readBody(response), 'the held expectation answer body'),
    ).toBe('accepted held expectation body')
    expect(seen).toEqual([
      { expect: '100-continue', body: 'held expectation body' },
    ])
  })

  it('streams chunks of an answer one by one', async () => {
    let releaseSecond: (() => void) | undefined
    const { port } = await startServer((_request, response) => {
      response.writeHead(200, {
        'Content-Type': 'text/event-stream',
        'Cache-Control': 'no-cache',
      })
      response.flushHeaders()
      const gate = new Promise<void>((resolve) => {
        releaseSecond = resolve
      })
      response.write('first\n')
      void gate.then(() => {
        response.write('second\n')
        response.end()
      })
    })
    const proxy = await startProxy()
    const opened = openThroughProxy(
      proxy.server,
      new URL(`http://localhost:${port}/stream`),
    )
    const response = await within(opened.response, 'the stream headers')
    expect(response.statusCode).toBe(200)
    expect(response.headers['content-type']).toBe('text/event-stream')

    let received = ''
    let ended = false
    const firstArrived = new Promise<void>((resolve) => {
      response.on('data', (chunk: Buffer) => {
        received += chunk.toString('utf8')
        if (received === 'first\n') resolve()
      })
    })
    const finished = new Promise<void>((resolve) => {
      response.once('end', () => {
        ended = true
        resolve()
      })
    })
    response.resume()

    await within(firstArrived, 'the first chunk')
    expect(received).toBe('first\n')
    expect(ended).toBe(false)
    if (releaseSecond === undefined) {
      throw new Error('the stream had not opened its second chunk gate')
    }
    releaseSecond()
    await within(finished, 'the stream to end')
    expect(received).toBe('first\nsecond\n')
  })

  it('ends an open stream on both sides when interrupted', async () => {
    let serverClosed: (() => void) | undefined
    const serverDone = new Promise<void>((resolve) => {
      serverClosed = resolve
    })
    const { port } = await startServer((incoming, response) => {
      response.writeHead(200, { 'Content-Type': 'text/event-stream' })
      response.write('open\n')
      incoming.socket.once('close', () => serverClosed?.())
      response.once('close', () => serverClosed?.())
    })
    const proxy = await startProxy()
    const opened = openThroughProxy(
      proxy.server,
      new URL(`http://localhost:${port}/events`),
    )
    const response = await within(opened.response, 'the stream headers')
    const firstChunk = new Promise<void>((resolve) => {
      response.once('data', () => resolve())
    })
    const clientDone = new Promise<void>((resolve) => {
      const settle = (): void => resolve()
      response.once('close', settle)
      response.once('aborted', settle)
      opened.outgoing.once('error', settle)
      opened.outgoing.once('close', settle)
    })
    response.resume()
    await within(firstChunk, 'the first streamed chunk')

    proxy.interrupt()
    await within(
      Promise.all([clientDone, serverDone]),
      'both ends of the stream to close',
    )
  })

  it('holds a request while interrupted and forwards it after restore', async () => {
    const seen: Array<{
      readonly method?: string
      readonly url?: string
      readonly body: string
    }> = []
    const { port } = await startServer((incoming, response) => {
      const chunks: Buffer[] = []
      incoming.on('data', (chunk: Buffer) => chunks.push(chunk))
      incoming.on('end', () => {
        const body = Buffer.concat(chunks).toString('utf8')
        seen.push({ method: incoming.method, url: incoming.url, body })
        response.writeHead(200, { 'Content-Type': 'text/plain' })
        response.end(`answered ${body}`)
      })
    })
    const proxy = await startProxy()
    proxy.interrupt()
    const opened = openThroughProxy(
      proxy.server,
      new URL(`http://localhost:${port}/held`),
      {
        method: 'POST',
        headers: { 'Content-Type': 'text/plain' },
        body: 'held body',
      },
    )
    let answered = false
    void opened.response.then(
      () => {
        answered = true
      },
      () => {
        answered = true
      },
    )
    await within(written(opened.outgoing), 'the held request to be written')
    await within(proxy.waitForHeldRequests(1), 'the proxy to hold the request')
    expect(answered).toBe(false)
    expect(seen).toHaveLength(0)

    proxy.restore()
    const response = await within(opened.response, 'the held answer')
    const body = await within(readBody(response), 'the held answer body')
    expect(response.statusCode).toBe(200)
    expect(body).toBe('answered held body')
    expect(seen).toEqual([{ method: 'POST', url: '/held', body: 'held body' }])
  })

  it('drops a held request whose client goes away', async () => {
    let requestsSeen = 0
    const { port } = await startServer((_request, response) => {
      requestsSeen += 1
      response.end('unexpected')
    })
    const proxy = await startProxy()
    proxy.interrupt()
    const opened = openThroughProxy(
      proxy.server,
      new URL(`http://localhost:${port}/dropped`),
    )
    await within(written(opened.outgoing), 'the held request to be written')
    await within(proxy.waitForHeldRequests(1), 'the proxy to hold the request')
    expect(requestsSeen).toBe(0)

    opened.outgoing.destroy()
    await within(
      proxy.waitForHeldRequests(0),
      'the proxy to drop the closed request',
    )
    proxy.restore()
    expect(requestsSeen).toBe(0)
  })

  it('leaves no socket behind on stop', async () => {
    const upstreamSockets = new Set<Socket>()
    let serverClosed: (() => void) | undefined
    const upstreamDone = new Promise<void>((resolve) => {
      serverClosed = resolve
    })
    const { server, port } = await startServer((_request, response) => {
      response.writeHead(200, { 'Content-Type': 'text/event-stream' })
      response.write('open\n')
    })
    server.on('connection', (socket) => {
      upstreamSockets.add(socket)
      socket.once('close', () => {
        upstreamSockets.delete(socket)
        serverClosed?.()
      })
    })
    const proxy = await startProxy()
    const proxyURL = new URL(proxy.server)
    const opened = openThroughProxy(
      proxy.server,
      new URL(`http://localhost:${port}/events`),
    )
    const response = await within(opened.response, 'the stream headers')
    const firstChunk = new Promise<void>((resolve) => {
      response.once('data', () => resolve())
    })
    const clientDone = new Promise<void>((resolve) => {
      response.once('close', () => resolve())
      response.once('aborted', () => resolve())
    })
    response.resume()
    await within(firstChunk, 'the first chunk')
    expect(upstreamSockets.size).toBe(1)

    await within(proxy.stop(), 'the proxy to stop')
    await within(clientDone, 'the client connection to close')
    await within(upstreamDone, 'the upstream connection to close')
    expect(upstreamSockets.size).toBe(0)

    const refused = connect({
      host: proxyURL.hostname,
      port: Number(proxyURL.port),
    })
    sockets.push(refused)
    await within(
      new Promise<void>((resolve, reject) => {
        refused.once('connect', () => {
          reject(new Error('the stopped proxy accepted a connection'))
        })
        refused.once('error', (error: Error) => {
          const code = (error as NodeJS.ErrnoException).code
          if (code === 'ECONNREFUSED') resolve()
          else reject(error)
        })
      }),
      'the stopped proxy port to refuse connections',
    )
  })

  it('closes the connection without answering when the server cannot be reached', async () => {
    const proxy = await startProxy()
    const proxyURL = new URL(proxy.server)
    const [closedPort] = await freePorts(1)
    if (closedPort === undefined) {
      throw new Error('no closed loopback port was allocated')
    }
    const socket = connect({
      host: proxyURL.hostname,
      port: Number(proxyURL.port),
    })
    sockets.push(socket)
    await within(
      new Promise<void>((resolve, reject) => {
        socket.once('connect', resolve)
        socket.once('error', reject)
      }),
      'the connection to the proxy',
    )
    let received = ''
    socket.on('data', (chunk: Buffer) => {
      received += chunk.toString('utf8')
    })
    socket.on('error', () => undefined)
    const closed = new Promise<void>((resolve) => {
      socket.once('close', resolve)
    })
    socket.write(
      `GET http://127.0.0.1:${closedPort}/ HTTP/1.1\r\n` +
        `Host: 127.0.0.1:${closedPort}\r\n` +
        `Connection: close\r\n\r\n`,
    )
    await within(closed, 'the proxy to close the connection')
    expect(received).toBe('')
  })
})

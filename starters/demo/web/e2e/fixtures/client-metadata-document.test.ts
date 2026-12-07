import { mkdtemp, readFile, rm } from 'node:fs/promises'
import type { IncomingHttpHeaders, IncomingMessage } from 'node:http'
import { request as httpsRequest } from 'node:https'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import {
  startClientMetadataDocument,
  type ClientMetadataDocument,
} from './client-metadata-document'

const callback = 'http://127.0.0.1:41000/callback'
const clientName = 'E2E Self-Described Tool'

interface TextResponse {
  readonly status: number
  readonly headers: IncomingHttpHeaders
  readonly body: string
}

function send(url: URL, ca?: string): Promise<TextResponse> {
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
    const outgoing = httpsRequest(
      url,
      { method: 'GET', ...(ca === undefined ? {} : { ca }) },
      onResponse,
    )
    outgoing.on('error', reject)
    outgoing.end()
  })
}

describe('the client metadata document', () => {
  let dir: string
  let documents: ClientMetadataDocument[]

  beforeEach(async () => {
    dir = await mkdtemp(join(tmpdir(), 'speed-e2e-client-metadata-test-'))
    documents = []
  })

  afterEach(async () => {
    await Promise.all(documents.map((document) => document.stop()))
    await rm(dir, { recursive: true, force: true })
  })

  async function start(
    input: {
      readonly dir?: string
      readonly clientName?: string
      readonly redirectURIs?: readonly string[]
    } = {},
  ): Promise<ClientMetadataDocument> {
    const document = await startClientMetadataDocument({
      dir: input.dir ?? dir,
      clientName: input.clientName ?? clientName,
      redirectURIs: input.redirectURIs ?? [callback],
    })
    documents.push(document)
    return document
  }

  it('serves a document whose client_id is its own URL and whose redirect URIs are the callback', async () => {
    const document = await start()
    const ca = await readFile(document.rootCAPath, 'utf8')

    const answer = await send(new URL(document.clientID), ca)
    expect(answer.status).toBe(200)
    expect(answer.headers['content-type']).toContain('application/json')
    expect(answer.headers['cache-control']).toBe('public, max-age=300')
    expect(JSON.parse(answer.body)).toEqual({
      client_id: document.clientID,
      client_name: clientName,
      redirect_uris: [callback],
      token_endpoint_auth_method: 'none',
    })
    expect(new URL(document.clientID).protocol).toBe('https:')
    expect(new URL(document.clientID).pathname).not.toBe('/')
  })

  it('is trusted only through the root it mints', async () => {
    const document = await start()

    await expect(send(new URL(document.clientID))).rejects.toThrow()
    const ca = await readFile(document.rootCAPath, 'utf8')
    expect((await send(new URL(document.clientID), ca)).status).toBe(200)
  })

  it('mints a fresh root for every instance', async () => {
    const first = await start({ dir: join(dir, 'first') })
    const second = await start({ dir: join(dir, 'second') })
    const firstCA = await readFile(first.rootCAPath, 'utf8')
    const secondCA = await readFile(second.rootCAPath, 'utf8')

    expect(firstCA).not.toBe(secondCA)
    await expect(
      send(new URL(first.clientID), secondCA),
    ).rejects.toThrow()
    await expect(
      send(new URL(second.clientID), firstCA),
    ).rejects.toThrow()
    expect((await send(new URL(second.clientID), secondCA)).status).toBe(200)
  })

  it('answers 404 off its path and stops serving when stopped', async () => {
    const document = await start()
    const ca = await readFile(document.rootCAPath, 'utf8')

    const other = new URL(document.clientID)
    other.pathname = '/elsewhere'
    expect((await send(other, ca)).status).toBe(404)

    await document.stop()
    await expect(send(new URL(document.clientID), ca)).rejects.toThrow()
  })
})

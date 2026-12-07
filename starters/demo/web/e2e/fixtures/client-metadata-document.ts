import { createServer as createHttpsServer } from 'node:https'
import { join } from 'node:path'
import type { ServerResponse } from 'node:http'

import { close, listen, mintServerCertificate } from './identity-provider'

export interface ClientMetadataDocumentBody {
  readonly client_id: string
  readonly client_name: string
  readonly redirect_uris: readonly string[]
  readonly token_endpoint_auth_method: 'none'
}

export interface ClientMetadataDocumentOptions {
  readonly dir: string
  readonly clientName: string
  readonly redirectURIs: readonly string[]
}

export interface ClientMetadataDocument {
  readonly clientID: string
  readonly rootCAPath: string
  readonly document: ClientMetadataDocumentBody
  stop(): Promise<void>
}

const DOCUMENT_PATH = '/client-metadata.json'

function writeJSON(
  response: ServerResponse,
  status: number,
  body: unknown,
): void {
  const payload = JSON.stringify(body)
  response.writeHead(status, {
    'Content-Type': 'application/json',
    'Content-Length': Buffer.byteLength(payload),
    'Cache-Control': status === 200 ? 'public, max-age=300' : 'no-store',
  })
  response.end(payload)
}

export async function startClientMetadataDocument(
  options: ClientMetadataDocumentOptions,
): Promise<ClientMetadataDocument> {
  if (options.redirectURIs.length === 0) {
    throw new Error('a client metadata document needs a redirect URI')
  }
  const { certificate, privateKeyPEM, caPath } = await mintServerCertificate(
    join(options.dir, 'client-metadata-document'),
  )
  const held: { document?: ClientMetadataDocumentBody } = {}
  const server = createHttpsServer(
    { cert: certificate, key: privateKeyPEM },
    (request, response) => {
      const url = new URL(request.url ?? '/', 'https://127.0.0.1')
      if (request.method !== 'GET' || url.pathname !== DOCUMENT_PATH) {
        writeJSON(response, 404, { error: 'not_found' })
        return
      }
      if (held.document === undefined) {
        writeJSON(response, 503, { error: 'temporarily_unavailable' })
        return
      }
      writeJSON(response, 200, held.document)
    },
  )

  try {
    await listen(server, 0)
  } catch (error) {
    await close(server)
    throw error
  }
  const address = server.address()
  if (address === null || typeof address === 'string') {
    await close(server)
    throw new Error('the client metadata document did not bind a TCP address')
  }
  const clientID = `https://127.0.0.1:${address.port}${DOCUMENT_PATH}`
  held.document = {
    client_id: clientID,
    client_name: options.clientName,
    redirect_uris: [...options.redirectURIs],
    token_endpoint_auth_method: 'none',
  }
  const document = held.document

  let stopped = false
  return {
    clientID,
    rootCAPath: caPath,
    document,
    async stop(): Promise<void> {
      if (stopped) return
      stopped = true
      await close(server)
    },
  }
}

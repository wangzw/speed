import { afterEach, describe, expect, it, vi } from 'vitest'
import { restoreRealTimers } from '@speed/test-utils/timers'
import { countExportedRecords, exportFileName, saveBlob } from './export-file.js'
import { captureDownloads } from '../../test-utils/download.js'

describe('exportFileName', () => {
  it('writes the export instant in compact UTC', () => {
    expect(exportFileName(new Date('2026-10-24T10:15:00Z'))).toBe(
      'audit-records-20261024T101500Z.ndjson',
    )
  })

  it('zero-pads every single-digit component', () => {
    expect(exportFileName(new Date('2026-01-02T03:04:05Z'))).toBe(
      'audit-records-20260102T030405Z.ndjson',
    )
  })

  it('carries the instant in UTC rather than the process-local zone', () => {
    expect(exportFileName(new Date('2026-03-01T01:30:00+02:00'))).toBe(
      'audit-records-20260228T233000Z.ndjson',
    )
  })
})

function streamOf(...chunks: readonly string[]): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder()
  return new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk))
      }
      controller.close()
    },
  })
}

describe('countExportedRecords', () => {
  it('counts one record per non-empty line', async () => {
    expect(await countExportedRecords(streamOf('{"id":"1"}\n{"id":"2"}\n'))).toBe(2)
  })

  it('ignores the trailing newline, blank lines and whitespace-only lines', async () => {
    expect(
      await countExportedRecords(streamOf('{"id":"1"}\n\n   \n{"id":"2"}\n\n')),
    ).toBe(2)
  })

  it('counts a final record that has no trailing newline and tolerates CRLF', async () => {
    expect(await countExportedRecords(streamOf('{"id":"1"}\r\n{"id":"2"}'))).toBe(2)
  })

  it('counts nothing in an empty export', async () => {
    expect(await countExportedRecords(streamOf())).toBe(0)
    expect(await countExportedRecords(streamOf(''))).toBe(0)
    expect(await countExportedRecords(streamOf('\n'))).toBe(0)
  })

  it('scans lines whose content and newline fall in two chunks', async () => {
    expect(
      await countExportedRecords(
        streamOf('{"id":"1"}\r', '\n{"id":"2', '"}\n  ', '  \n{"id":"3"}'),
      ),
    ).toBe(3)
  })
})

describe('saveBlob', () => {
  let capture: ReturnType<typeof captureDownloads> | undefined

  afterEach(async () => {
    capture?.restore()
    capture = undefined
    await restoreRealTimers()
  })

  it('downloads the bytes under the given name and revokes the URL after a turn', () => {
    vi.useFakeTimers()
    capture = captureDownloads()
    const blob = new Blob(['{"id":"rec-1"}\n'], {
      type: 'application/x-ndjson',
    })

    saveBlob(blob, 'audit-records-20261024T101500Z.ndjson')

    expect(capture.blobs()).toEqual([blob])
    const downloads = capture.downloads()
    expect(downloads).toHaveLength(1)
    expect(downloads[0]!.fileName).toBe(
      'audit-records-20261024T101500Z.ndjson',
    )
    expect(downloads[0]!.href).toBe('blob:captured-1')
    expect(document.querySelector('a')).toBeNull()
    expect(capture.revoked()).toEqual([])
    vi.runAllTimers()
    expect(capture.revoked()).toEqual(['blob:captured-1'])
  })
})

/** The audit export's file name and browser handoff. */

const EXPORT_FILE_PREFIX = 'audit-records-'
const EXPORT_FILE_SUFFIX = '.ndjson'

/** The compact UTC instant the export file name carries, as the route names it. */
function compactInstant(at: Date): string {
  return at.toISOString().replaceAll('-', '').replaceAll(':', '').replace(/\.\d+Z$/, 'Z')
}

/** The download name for an export started at the given instant. */
export function exportFileName(at: Date): string {
  return `${EXPORT_FILE_PREFIX}${compactInstant(at)}${EXPORT_FILE_SUFFIX}`
}

/**
 * Saves the exported bytes as a file download under the given name. The
 * anchor is appended before clicking: a detached anchor's click does not
 * start a download everywhere.
 */
export function saveBlob(blob: Blob, fileName: string): void {
  const url = URL.createObjectURL(blob)
  const revoke = URL.revokeObjectURL
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = fileName
  anchor.rel = 'noopener'
  anchor.hidden = true
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  // Revoke on a later tick: the browser starts the download asynchronously,
  // and revoking first can cancel it.
  setTimeout(() => {
    revoke(url)
  }, 0)
}

const NEWLINE = 0x0a

/** Whether the byte is ASCII whitespace: space, tab, line feed, vertical tab, form feed or carriage return. */
function isBlankByte(byte: number): boolean {
  return byte === 0x20 || (byte >= 0x09 && byte <= 0x0d)
}

/**
 * The number of records in NDJSON export content: its lines holding anything
 * but ASCII whitespace. The content is scanned chunk by chunk, so a line may
 * span chunks and the export is never held in memory as one string.
 */
export async function countExportedRecords(
  content: ReadableStream<Uint8Array>,
): Promise<number> {
  const reader = content.getReader()
  let count = 0
  let lineHasContent = false
  try {
    let chunk = await reader.read()
    while (!chunk.done) {
      const bytes = chunk.value
      for (let index = 0; index < bytes.length; index += 1) {
        const byte = bytes[index]!
        if (byte === NEWLINE) {
          if (lineHasContent) {
            count += 1
          }
          lineHasContent = false
        } else if (!isBlankByte(byte)) {
          lineHasContent = true
        }
      }
      chunk = await reader.read()
    }
  } finally {
    reader.releaseLock()
  }
  return lineHasContent ? count + 1 : count
}

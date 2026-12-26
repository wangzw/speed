/**
 * vitest setup for admin-ui tests: the shared setup plus a desktop-true
 * window.matchMedia default, which jsdom lacks and AppShell's responsive split
 * needs, and a Blob.stream, which jsdom's Blob lacks and the audit export's
 * record count reads through.
 */
import '@speed/test-utils/setup'
import { mockMatchMedia } from '@speed/test-utils/matchMedia'
import { beforeEach } from 'vitest'

beforeEach(() => {
  mockMatchMedia(true)
})

if (typeof Blob !== 'undefined' && typeof Blob.prototype.stream !== 'function') {
  Blob.prototype.stream = function stream(this: Blob) {
    const bytes = this.arrayBuffer()
    return new ReadableStream<Uint8Array<ArrayBuffer>>({
      async start(controller) {
        controller.enqueue(new Uint8Array(await bytes))
        controller.close()
      },
    })
  }
}

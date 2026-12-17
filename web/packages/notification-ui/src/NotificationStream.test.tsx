import { describe, expect, it, vi } from 'vitest'
import { restoreRealTimers } from '@speed/test-utils/timers'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import type { ReactElement } from 'react'
import { ApiError } from '@speed/api-client'
import type {
  EventStreamHandle,
  EventStreamOpener,
  EventStreamOptions,
  SpeedClient,
} from '@speed/api-client'
import { getNotificationInboxListMessagesQueryKey } from '@speed/api-sdk'
import { TenantProvider, tenantQueryKey } from '@speed/auth-core'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import {
  errorResponse,
  jsonResponse,
  makeRealClientRigWithoutSession,
  type RealCall,
  type RealResponder,
} from '../test-utils/real-client.js'
import { renderWithProviders, TEST_TENANT_ID } from '../test-utils/render.js'
import { NotificationBell } from './NotificationBell.js'
import { NotificationInbox } from './NotificationInbox.js'
import { NotificationStreamProvider } from './NotificationStream.js'

const STREAM_PATH = '/api/v1/notifications/stream'
const MESSAGES_PATH = '/api/v1/notifications/messages'
const UNREAD_PATH = '/api/v1/notifications/messages/unread-count'

interface OpenedStream {
  readonly path: string
  readonly options: EventStreamOptions
  closed: number
}

function fakeOpener(): {
  readonly opened: OpenedStream[]
  readonly opener: EventStreamOpener
} {
  const opened: OpenedStream[] = []
  const opener: EventStreamOpener = (path, options) => {
    const record: OpenedStream = { path, options, closed: 0 }
    opened.push(record)
    const handle: EventStreamHandle = {
      close: () => {
        record.closed += 1
      },
    }
    return handle
  }
  return { opened, opener }
}

describe('NotificationStreamProvider', () => {
  it('opens the stream path and re-reads on a message frame', async () => {
    const { opened, opener } = fakeOpener()
    const { queryClient, unmount } = renderWithProviders(
      <NotificationStreamProvider openStream={opener}>
        <div>content</div>
      </NotificationStreamProvider>,
    )
    const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
    expect(opened).toHaveLength(1)
    expect(opened[0]?.path).toBe(STREAM_PATH)

    act(() => {
      opened[0]?.options.onEvent({ event: 'message', data: '{"message_id":"m1"}' })
    })
    expect(invalidate).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: [TEST_TENANT_ID, '/api/v1/notifications/messages'] }),
    )
    expect(invalidate).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: [TEST_TENANT_ID, '/api/v1/notifications/messages/unread-count'],
      }),
    )

    invalidate.mockClear()
    act(() => {
      opened[0]?.options.onEvent({ event: 'comment', data: 'ignored' })
    })
    expect(invalidate).not.toHaveBeenCalled()

    unmount()
    expect(opened[0]?.closed).toBe(1)
  })

  it('re-registers the stream when the identity generation changes', async () => {
    const user = userEvent.setup()
    const { opened, opener } = fakeOpener()
    function Harness(): ReactElement {
      const [generation, setGeneration] = useState(0)
      return (
        <>
          <button type="button" onClick={() => setGeneration((n) => n + 1)}>
            bump
          </button>
          <NotificationStreamProvider
            openStream={opener}
            identityGeneration={generation}
          >
            <div>content</div>
          </NotificationStreamProvider>
        </>
      )
    }
    renderWithProviders(<Harness />)
    expect(opened).toHaveLength(1)

    await user.click(screen.getByRole('button', { name: 'bump' }))
    expect(opened).toHaveLength(2)
    expect(opened[0]?.closed).toBe(1)
    expect(opened[1]?.path).toBe(STREAM_PATH)
  })

  it('reconnects after the connection ends', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      expect(opened).toHaveLength(1)
      act(() => {
        opened[0]?.options.onClose?.()
      })
      act(() => {
        vi.advanceTimersByTime(2000)
      })
      expect(opened.length).toBeGreaterThanOrEqual(2)
      expect(opened[1]?.path).toBe(STREAM_PATH)
    } finally {
      await restoreRealTimers()
    }
  })

  it('reconnects at the base delay when a failure fires onError then onClose', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      expect(opened).toHaveLength(1)
      act(() => {
        opened[0]?.options.onError?.(
          new ApiError({ status: 0, code: 'client.network', attempts: 1 }),
        )
        opened[0]?.options.onClose?.()
      })
      act(() => {
        vi.advanceTimersByTime(999)
      })
      expect(opened).toHaveLength(1)
      act(() => {
        vi.advanceTimersByTime(1)
      })
      expect(opened).toHaveLength(2)
      expect(opened[1]?.path).toBe(STREAM_PATH)
    } finally {
      await restoreRealTimers()
    }
  })

  it('is inert when the host mounts no opener', () => {    const { opened } = fakeOpener()
    const rendered = render(
      <NotificationStreamProvider>
        <div>content</div>
      </NotificationStreamProvider>,
    )
    expect(opened).toHaveLength(0)
    rendered.unmount()
  })

  it('opens nothing while disabled, then opens once enabled', async () => {
    const { opened, opener } = fakeOpener()
    function Gated() {
      const [enabled, setEnabled] = useState(false)
      return (
        <>
          <button type="button" onClick={() => setEnabled(true)}>
            enable
          </button>
          <NotificationStreamProvider openStream={opener} enabled={enabled}>
            <div>content</div>
          </NotificationStreamProvider>
        </>
      )
    }
    renderWithProviders(<Gated />)
    expect(opened).toHaveLength(0)
    await userEvent.click(screen.getByRole('button', { name: 'enable' }))
    expect(opened).toHaveLength(1)
  })

  it('stops reconnecting after the admission layer refuses with a bare 404', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      expect(opened).toHaveLength(1)
      act(() => {
        opened[0]?.options.onError?.(
          new ApiError({ status: 404, code: 'client.http.404', attempts: 1 }),
        )
        opened[0]?.options.onClose?.()
      })
      act(() => {
        vi.advanceTimersByTime(120_000)
      })
      expect(opened).toHaveLength(1)
    } finally {
      await restoreRealTimers()
    }
  })

  it('reads the refusal off the answer status, not only an ApiError code', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      act(() => {
        opened[0]?.options.onError?.({
          status: 404,
        } as unknown as ApiError)
        opened[0]?.options.onClose?.()
      })
      act(() => {
        vi.advanceTimersByTime(120_000)
      })
      expect(opened).toHaveLength(1)
    } finally {
      await restoreRealTimers()
    }
  })

  it("keeps reconnecting after the module's own typed 404", async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      act(() => {
        opened[0]?.options.onError?.(
          new ApiError({
            status: 404,
            code: 'notification.message_not_found',
            attempts: 1,
          }),
        )
        opened[0]?.options.onClose?.()
      })
      act(() => {
        vi.advanceTimersByTime(1000)
      })
      expect(opened).toHaveLength(2)
    } finally {
      await restoreRealTimers()
    }
  })

  it('reopens after a refusal when the tenant changes', () => {
    const { opened, opener } = fakeOpener()
    function TenantHarness(): ReactElement {
      const [tenantId, setTenantId] = useState(TEST_TENANT_ID)
      return (
        <>
          <button type="button" onClick={() => setTenantId('other-tenant')}>
            switch
          </button>
          <TenantProvider tenantId={tenantId}>
            <NotificationStreamProvider openStream={opener}>
              <div>content</div>
            </NotificationStreamProvider>
          </TenantProvider>
        </>
      )
    }
    renderWithProviders(<TenantHarness />)
    expect(opened).toHaveLength(1)
    act(() => {
      opened[0]?.options.onError?.(
        new ApiError({ status: 404, code: 'client.http.404', attempts: 1 }),
      )
      opened[0]?.options.onClose?.()
    })
    expect(opened).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: 'switch' }))
    expect(opened).toHaveLength(2)
    expect(opened[1]?.path).toBe(STREAM_PATH)
  })

  it('reopens after a refusal when a hidden tab becomes visible', () => {
    const { opened, opener } = fakeOpener()
    renderWithProviders(
      <NotificationStreamProvider openStream={opener}>
        <div>content</div>
      </NotificationStreamProvider>,
    )
    expect(opened).toHaveLength(1)
    act(() => {
      opened[0]?.options.onError?.(
        new ApiError({ status: 404, code: 'client.http.404', attempts: 1 }),
      )
      opened[0]?.options.onClose?.()
    })
    expect(opened).toHaveLength(1)
    try {
      act(() => {
        setDocumentVisibility('hidden')
        document.dispatchEvent(new Event('visibilitychange'))
      })
      act(() => {
        setDocumentVisibility('visible')
        document.dispatchEvent(new Event('visibilitychange'))
      })
      expect(opened).toHaveLength(2)
      expect(opened[1]?.path).toBe(STREAM_PATH)
    } finally {
      Reflect.deleteProperty(document, 'visibilityState')
    }
  })

  it('invalidates both tenant keys once when a closed stream opens again', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      const { queryClient } = renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      act(() => {
        opened[0]?.options.onOpen?.()
      })
      expect(invalidate).not.toHaveBeenCalled()

      act(() => {
        opened[0]?.options.onClose?.()
      })
      act(() => {
        vi.advanceTimersByTime(1000)
      })
      expect(opened).toHaveLength(2)
      expect(invalidate).not.toHaveBeenCalled()

      act(() => {
        opened[1]?.options.onOpen?.()
      })
      expect(invalidate).toHaveBeenCalledTimes(2)
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, MESSAGES_PATH],
        }),
      )
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, UNREAD_PATH],
        }),
      )
    } finally {
      await restoreRealTimers()
    }
  })

  it('invalidates once after several failed attempts when the stream finally opens', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      const { queryClient } = renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      const fail = (index: number): void => {
        opened[index]?.options.onError?.(
          new ApiError({ status: 0, code: 'client.network', attempts: 1 }),
        )
        opened[index]?.options.onClose?.()
      }

      act(() => fail(0))
      act(() => {
        vi.advanceTimersByTime(1000)
      })
      expect(opened).toHaveLength(2)
      act(() => fail(1))
      act(() => {
        vi.advanceTimersByTime(2000)
      })
      expect(opened).toHaveLength(3)
      act(() => fail(2))
      act(() => {
        vi.advanceTimersByTime(4000)
      })
      expect(opened).toHaveLength(4)
      expect(invalidate).not.toHaveBeenCalled()

      act(() => {
        opened[3]?.options.onOpen?.()
      })
      expect(invalidate).toHaveBeenCalledTimes(2)
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, MESSAGES_PATH],
        }),
      )
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, UNREAD_PATH],
        }),
      )
    } finally {
      await restoreRealTimers()
    }
  })

  it('invalidates once when a later attempt opens after the mount attempt fails', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      const { queryClient } = renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      act(() => {
        opened[0]?.options.onError?.(
          new ApiError({ status: 0, code: 'client.network', attempts: 1 }),
        )
        opened[0]?.options.onClose?.()
      })
      expect(invalidate).not.toHaveBeenCalled()

      act(() => {
        vi.advanceTimersByTime(1000)
      })
      expect(opened).toHaveLength(2)
      act(() => {
        opened[1]?.options.onOpen?.()
      })
      expect(invalidate).toHaveBeenCalledTimes(2)
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, MESSAGES_PATH],
        }),
      )
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, UNREAD_PATH],
        }),
      )
    } finally {
      await restoreRealTimers()
    }
  })

  it('invalidates once when the stream opens again after the tab was hidden', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      const { queryClient } = renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      act(() => {
        opened[0]?.options.onOpen?.()
      })
      expect(invalidate).not.toHaveBeenCalled()

      act(() => {
        setDocumentVisibility('hidden')
        document.dispatchEvent(new Event('visibilitychange'))
      })
      expect(opened[0]?.closed).toBe(1)
      expect(invalidate).not.toHaveBeenCalled()

      act(() => {
        setDocumentVisibility('visible')
        document.dispatchEvent(new Event('visibilitychange'))
      })
      expect(opened).toHaveLength(2)
      expect(invalidate).not.toHaveBeenCalled()

      act(() => {
        opened[1]?.options.onOpen?.()
      })
      expect(invalidate).toHaveBeenCalledTimes(2)
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, MESSAGES_PATH],
        }),
      )
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, UNREAD_PATH],
        }),
      )
    } finally {
      Reflect.deleteProperty(document, 'visibilityState')
      await restoreRealTimers()
    }
  })

  it('invalidates once when a stream mounted in a hidden tab opens on becoming visible', async () => {
    setDocumentVisibility('hidden')
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      const { queryClient } = renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      expect(opened).toHaveLength(0)
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')

      act(() => {
        setDocumentVisibility('visible')
        document.dispatchEvent(new Event('visibilitychange'))
      })
      expect(opened).toHaveLength(1)
      expect(invalidate).not.toHaveBeenCalled()

      act(() => {
        opened[0]?.options.onOpen?.()
      })
      expect(invalidate).toHaveBeenCalledTimes(2)
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, MESSAGES_PATH],
        }),
      )
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: [TEST_TENANT_ID, UNREAD_PATH],
        }),
      )
    } finally {
      Reflect.deleteProperty(document, 'visibilityState')
      await restoreRealTimers()
    }
  })

  it('reads nothing when the mount attempt opens at once', () => {
    const { opened, opener } = fakeOpener()
    const { queryClient } = renderWithProviders(
      <NotificationStreamProvider openStream={opener}>
        <div>content</div>
      </NotificationStreamProvider>,
    )
    const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
    act(() => {
      opened[0]?.options.onOpen?.()
    })
    expect(invalidate).not.toHaveBeenCalled()
  })

  it('invalidates nothing when a tenant change closes the subscription before a late onOpen', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      function TenantHarness(): ReactElement {
        const [tenantId, setTenantId] = useState(TEST_TENANT_ID)
        return (
          <>
            <button type="button" onClick={() => setTenantId('other-tenant')}>
              switch
            </button>
            <TenantProvider tenantId={tenantId}>
              <NotificationStreamProvider openStream={opener}>
                <div>content</div>
              </NotificationStreamProvider>
            </TenantProvider>
          </>
        )
      }
      const { queryClient } = renderWithProviders(<TenantHarness />)
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      expect(opened).toHaveLength(1)
      act(() => {
        opened[0]?.options.onClose?.()
      })
      fireEvent.click(screen.getByRole('button', { name: 'switch' }))
      expect(opened).toHaveLength(2)

      act(() => {
        opened[0]?.options.onOpen?.()
      })
      expect(invalidate).not.toHaveBeenCalled()
      act(() => {
        opened[1]?.options.onOpen?.()
      })
      expect(invalidate).not.toHaveBeenCalled()
    } finally {
      await restoreRealTimers()
    }
  })

  it('invalidates nothing when an identity bump closes the subscription before a late onOpen', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      function IdentityHarness(): ReactElement {
        const [generation, setGeneration] = useState(0)
        return (
          <>
            <button
              type="button"
              onClick={() => setGeneration((n) => n + 1)}
            >
              bump
            </button>
            <NotificationStreamProvider
              openStream={opener}
              identityGeneration={generation}
            >
              <div>content</div>
            </NotificationStreamProvider>
          </>
        )
      }
      const { queryClient } = renderWithProviders(<IdentityHarness />)
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      expect(opened).toHaveLength(1)
      act(() => {
        opened[0]?.options.onClose?.()
      })
      fireEvent.click(screen.getByRole('button', { name: 'bump' }))
      expect(opened).toHaveLength(2)

      act(() => {
        opened[0]?.options.onOpen?.()
      })
      expect(invalidate).not.toHaveBeenCalled()
      act(() => {
        opened[1]?.options.onOpen?.()
      })
      expect(invalidate).not.toHaveBeenCalled()
    } finally {
      await restoreRealTimers()
    }
  })

  it('keeps the reconnect waits at 1, 2 and 4 seconds across openings without a frame', async () => {
    vi.useFakeTimers()
    try {
      const { opened, opener } = fakeOpener()
      renderWithProviders(
        <NotificationStreamProvider openStream={opener}>
          <div>content</div>
        </NotificationStreamProvider>,
      )
      act(() => {
        opened[0]?.options.onOpen?.()
      })
      for (const [delay, count] of [
        [1000, 1],
        [2000, 2],
        [4000, 3],
      ] as const) {
        act(() => {
          opened[count - 1]?.options.onClose?.()
        })
        act(() => {
          vi.advanceTimersByTime(delay - 1)
        })
        expect(opened).toHaveLength(count)
        act(() => {
          vi.advanceTimersByTime(1)
        })
        expect(opened).toHaveLength(count + 1)
        act(() => {
          opened[count]?.options.onOpen?.()
        })
      }
    } finally {
      await restoreRealTimers()
    }
  })
})

interface TestStream {
  readonly response: Response
  readonly pushMessage: (messageId: string) => void
  readonly end: () => void
  readonly cancelled: () => boolean
}

function openTestStream(): TestStream {
  let controller!: ReadableStreamDefaultController<Uint8Array>
  let cancelled = false
  const encoder = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(next) {
      controller = next
    },
    cancel() {
      cancelled = true
    },
  })
  return {
    response: new Response(stream, {
      status: 200,
      headers: { 'content-type': 'text/event-stream' },
    }),
    pushMessage: (messageId) => {
      controller.enqueue(
        encoder.encode(
          `event: message\ndata: ${JSON.stringify({ message_id: messageId })}\n\n`,
        ),
      )
    },
    end: () => {
      controller.close()
    },
    cancelled: () => cancelled,
  }
}

function notice(id: string, title: string): Record<string, unknown> {
  return {
    id,
    type_key: 'demo.thing.happened',
    group: 'demo',
    title,
    body: '',
    params: null,
    link: '',
    read_at: null,
    created_at: '2026-08-01T01:00:00.000Z',
  }
}

function countCalls(calls: readonly RealCall[], path: string): number {
  return calls.filter((call) => call.path === path).length
}

describe('NotificationStreamProvider with the real client', () => {
  it('re-reads the bell and the inbox once when the stream reopens after missed messages', async () => {
    const streams: TestStream[] = []
    const answers = {
      unread: 1,
      messages: [notice('m-old', 'Earlier notice')],
    }
    const respond: RealResponder = (call) => {
      if (call.path === STREAM_PATH) {
        const stream = openTestStream()
        streams.push(stream)
        return stream.response
      }
      if (call.path === UNREAD_PATH) {
        return jsonResponse(200, { unread: answers.unread })
      }
      if (call.path === MESSAGES_PATH) {
        return jsonResponse(200, {
          messages: answers.messages,
          total: answers.messages.length,
        })
      }
      return jsonResponse(404, { code: 'notification.bad_request' })
    }
    const rig = makeRealClientRigWithoutSession(respond)
    rig.store.set('access-1')
    const openStream: EventStreamOpener = (path, options) =>
      (rig.api as SpeedClient).openEventStream(path, options)
    renderWithProviders(
      <NotificationStreamProvider openStream={openStream}>
        <NotificationBell onClick={() => undefined} />
        <NotificationInbox />
      </NotificationStreamProvider>,
    )

    expect(await screen.findByText('Earlier notice')).toBeInTheDocument()
    expect(
      await screen.findByRole('button', {
        name: zhCN.bell.labelWithCount.replace('{{n}}', '1'),
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(streams).toHaveLength(1))
    expect(countCalls(rig.calls, MESSAGES_PATH)).toBe(1)
    expect(countCalls(rig.calls, UNREAD_PATH)).toBe(1)

    await act(async () => {
      streams[0]?.end()
    })
    answers.unread = 2
    answers.messages = [
      notice('m-new', 'New notice'),
      notice('m-old', 'Earlier notice'),
    ]
    expect(countCalls(rig.calls, MESSAGES_PATH)).toBe(1)
    expect(countCalls(rig.calls, UNREAD_PATH)).toBe(1)

    await waitFor(() => expect(streams).toHaveLength(2))
    expect(await screen.findByText('New notice')).toBeInTheDocument()
    expect(
      await screen.findByRole('button', {
        name: zhCN.bell.labelWithCount.replace('{{n}}', '2'),
      }),
    ).toBeInTheDocument()
    expect(countCalls(rig.calls, MESSAGES_PATH)).toBe(2)
    expect(countCalls(rig.calls, UNREAD_PATH)).toBe(2)
  })

  it('reads only the count and marks an unobserved cached list stale on reopen', async () => {
    const streams: TestStream[] = []
    const answers = { unread: 1, messages: [] as Record<string, unknown>[] }
    const respond: RealResponder = (call) => {
      if (call.path === STREAM_PATH) {
        const stream = openTestStream()
        streams.push(stream)
        return stream.response
      }
      if (call.path === UNREAD_PATH) {
        return jsonResponse(200, { unread: answers.unread })
      }
      if (call.path === MESSAGES_PATH) {
        return jsonResponse(200, {
          messages: answers.messages,
          total: answers.messages.length,
        })
      }
      return jsonResponse(404, { code: 'notification.bad_request' })
    }
    const rig = makeRealClientRigWithoutSession(respond)
    rig.store.set('access-1')
    const openStream: EventStreamOpener = (path, options) =>
      (rig.api as SpeedClient).openEventStream(path, options)
    const { queryClient } = renderWithProviders(
      <NotificationStreamProvider openStream={openStream}>
        <NotificationBell onClick={() => undefined} />
      </NotificationStreamProvider>,
    )

    expect(
      await screen.findByRole('button', {
        name: zhCN.bell.labelWithCount.replace('{{n}}', '1'),
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(streams).toHaveLength(1))
    expect(countCalls(rig.calls, UNREAD_PATH)).toBe(1)
    expect(countCalls(rig.calls, MESSAGES_PATH)).toBe(0)

    const listKey = tenantQueryKey(
      TEST_TENANT_ID,
      ...getNotificationInboxListMessagesQueryKey(),
    )
    const cached = { messages: [notice('m-old', 'Earlier notice')], total: 1 }
    queryClient.setQueryData(listKey, cached)

    await act(async () => {
      streams[0]?.end()
    })
    answers.unread = 2
    expect(countCalls(rig.calls, UNREAD_PATH)).toBe(1)
    expect(countCalls(rig.calls, MESSAGES_PATH)).toBe(0)

    await waitFor(() => expect(streams).toHaveLength(2))
    expect(
      await screen.findByRole('button', {
        name: zhCN.bell.labelWithCount.replace('{{n}}', '2'),
      }),
    ).toBeInTheDocument()
    expect(countCalls(rig.calls, UNREAD_PATH)).toBe(2)
    expect(countCalls(rig.calls, MESSAGES_PATH)).toBe(0)
    expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(true)
    expect(queryClient.getQueryData(listKey)).toEqual(cached)
  })

  it('keeps the bell count and the stream open when the read on reopen fails, and reads again on the next frame', async () => {
    const streams: TestStream[] = []
    const answers = { unread: 1, messages: [] as Record<string, unknown>[] }
    let failNextUnread = false
    const respond: RealResponder = (call) => {
      if (call.path === STREAM_PATH) {
        const stream = openTestStream()
        streams.push(stream)
        return stream.response
      }
      if (call.path === UNREAD_PATH) {
        if (failNextUnread) {
          failNextUnread = false
          return errorResponse(400, 'notification.bad_request')
        }
        return jsonResponse(200, { unread: answers.unread })
      }
      if (call.path === MESSAGES_PATH) {
        return jsonResponse(200, {
          messages: answers.messages,
          total: answers.messages.length,
        })
      }
      return jsonResponse(404, { code: 'notification.bad_request' })
    }
    const rig = makeRealClientRigWithoutSession(respond)
    rig.store.set('access-1')
    const openStream: EventStreamOpener = (path, options) =>
      (rig.api as SpeedClient).openEventStream(path, options)
    renderWithProviders(
      <NotificationStreamProvider openStream={openStream}>
        <NotificationBell onClick={() => undefined} />
      </NotificationStreamProvider>,
    )

    expect(
      await screen.findByRole('button', {
        name: zhCN.bell.labelWithCount.replace('{{n}}', '1'),
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(streams).toHaveLength(1))
    expect(countCalls(rig.calls, UNREAD_PATH)).toBe(1)

    await act(async () => {
      streams[0]?.end()
    })
    failNextUnread = true
    answers.unread = 3
    await waitFor(() => expect(streams).toHaveLength(2))
    await waitFor(() => expect(countCalls(rig.calls, UNREAD_PATH)).toBe(2))

    expect(
      screen.getByRole('button', {
        name: zhCN.bell.labelWithCount.replace('{{n}}', '1'),
      }),
    ).toBeInTheDocument()
    expect(streams[1]?.cancelled()).toBe(false)

    await act(async () => {
      streams[1]?.pushMessage('m-new')
    })
    expect(
      await screen.findByRole('button', {
        name: zhCN.bell.labelWithCount.replace('{{n}}', '3'),
      }),
    ).toBeInTheDocument()
    expect(countCalls(rig.calls, UNREAD_PATH)).toBe(3)
    expect(streams).toHaveLength(2)
    expect(streams[1]?.cancelled()).toBe(false)
  })
})

function setDocumentVisibility(state: 'visible' | 'hidden'): void {
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => state,
  })
}

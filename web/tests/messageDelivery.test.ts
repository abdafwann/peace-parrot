import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { createMessageDelivery } from '../src/utils/messageDelivery.ts'

test('keeps failed message and attachment, then retries with the same request ID', async () => {
  const bodies: any[] = []
  let attempts = 0
  const delivery = createMessageDelivery({
    current: () => true,
    post: async (_channel, body) => {
      bodies.push(body)
      if (++attempts === 1) throw new Error('offline')
      return new Response(JSON.stringify({ id: 'server-message', content: body.content }), { status: 201 })
    },
  })
  const message = { requestId: 'request-1', channelId: 'channel', authorId: 'user', content: 'hello', attachments: [{ id: 'attachment' }], createdAt: '2026-01-01T00:00:00Z', session: 'session' }
  await delivery.submit(message)
  assert.equal(delivery.snapshot()[0].status, 'failed')
  assert.deepEqual(delivery.snapshot()[0].attachments, [{ id: 'attachment' }])
  await delivery.retry('request-1')
  assert.equal(delivery.snapshot()[0].status, 'sent')
  assert.equal(delivery.snapshot()[0].id, 'server-message')
  assert.equal(bodies[0].requestId, bodies[1].requestId)
})

test('a broadcast confirmation wins over a later network failure', async () => {
  let reject!: (reason: Error) => void
  const delivery = createMessageDelivery({ current: () => true, post: () => new Promise((_resolve, fail) => { reject = fail }) })
  const pending = delivery.submit({ requestId: 'request-1', channelId: 'channel', authorId: 'user', content: 'hello', attachments: [], createdAt: '2026-01-01T00:00:00Z', session: 'session' })
  delivery.confirm('request-1', 'user', 'server-message')
  reject(new Error('connection lost'))
  await pending
  assert.equal(delivery.snapshot()[0].status, 'sent')
  assert.equal(delivery.snapshot()[0].id, 'server-message')
})

test('an old session response cannot restore cleared messages', async () => {
  let current = true
  let finish!: (value: Response) => void
  const delivery = createMessageDelivery({ current: () => current, post: () => new Promise((resolve) => { finish = resolve }) })
  const pending = delivery.submit({ requestId: 'request-1', channelId: 'channel', authorId: 'user', content: 'hello', attachments: [], createdAt: '2026-01-01T00:00:00Z', session: 'session' })
  current = false
  delivery.clear()
  finish(new Response(JSON.stringify({ id: 'server-message' }), { status: 201 }))
  await pending
  assert.deepEqual(delivery.snapshot(), [])
})

test('a non-success response retains the message as failed', async () => {
  const delivery = createMessageDelivery({ current: () => true, post: async () => new Response('error', { status: 403 }) })
  await delivery.submit({ requestId: 'request-1', channelId: 'channel', authorId: 'user', content: 'hello', attachments: [], createdAt: '2026-01-01T00:00:00Z', session: 'session' })
  assert.equal(delivery.snapshot()[0].status, 'failed')
})

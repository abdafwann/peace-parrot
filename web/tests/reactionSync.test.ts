import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { createReactionSync } from '../src/utils/reactionSync.ts'

test('newer reaction fetch wins and maps the current user', async () => {
  const requests: Array<(value: Response) => void> = []
  const applied: unknown[] = []
  const sync = createReactionSync({
    fetch: () => new Promise<Response>((resolve) => requests.push(resolve)),
    current: () => true,
    apply: (_id, reactions) => applied.push(reactions),
  })
  const older = sync('message', 'user')
  const newer = sync('message', 'user')
  requests[1](new Response(JSON.stringify([{ emoji: '👍', count: 1, users: [{ id: 'user' }] }])))
  await newer
  requests[0](new Response('[]'))
  await older
  assert.deepEqual(applied, [[{ emoji: '👍', count: 1, reacted: true }]])
})

test('does not apply data after the session or channel changes', async () => {
  let current = true
  let finish!: (value: Response) => void
  const applied: unknown[] = []
  const sync = createReactionSync({
    fetch: () => new Promise<Response>((resolve) => { finish = resolve }),
    current: () => current,
    apply: (_id, reactions) => applied.push(reactions),
  })
  const pending = sync('message', 'user')
  current = false
  finish(new Response('[]'))
  await pending
  assert.deepEqual(applied, [])
})

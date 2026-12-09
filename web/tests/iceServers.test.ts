import { test } from 'node:test'
import { strict as assert } from 'node:assert'
import { FALLBACK_ICE_SERVERS, fetchIceServers, parseIceServers } from '../src/utils/iceServers.ts'

test('server ICE servers keep TURN credentials and drop junk', () => {
  const servers = parseIceServers({
    iceServers: [
      { urls: ['stun:stun.example:3478'] },
      { urls: ['turn:turn.example:3478', 'javascript:alert(1)'], username: '123:u', credential: 'c' },
      { urls: 'https://evil.example' },
    ],
  })
  assert.deepEqual(servers, [
    { urls: ['stun:stun.example:3478'] },
    { urls: ['turn:turn.example:3478'], username: '123:u', credential: 'c' },
  ])
})

test('missing or broken responses fall back to public STUN', async () => {
  assert.deepEqual(parseIceServers(null), FALLBACK_ICE_SERVERS)
  assert.deepEqual(parseIceServers({ iceServers: [] }), FALLBACK_ICE_SERVERS)
  assert.deepEqual(await fetchIceServers(async () => new Response('', { status: 500 })), FALLBACK_ICE_SERVERS)
  assert.deepEqual(await fetchIceServers(async () => { throw new Error('offline') }), FALLBACK_ICE_SERVERS)
})

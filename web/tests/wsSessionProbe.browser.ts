// A WebSocket handshake rejected by the server (revoked session) must sign the
// user out instead of reconnecting forever; a transient failure must not.
const result = document.getElementById('result')!

let sockets = 0
let meStatus = 401
class RejectedSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSING = 2
  static CLOSED = 3
  onopen: (() => void) | null = null
  onclose: ((e: { code: number; reason: string }) => void) | null = null
  onerror: ((e: unknown) => void) | null = null
  onmessage: ((e: unknown) => void) | null = null
  readyState = 0
  constructor() {
    sockets++
    // The browser reports a refused handshake as an abnormal close, never open.
    setTimeout(() => this.onclose?.({ code: 1006, reason: '' }), 10)
  }
  send() {}
  close() {}
}
;(window as unknown as { WebSocket: unknown }).WebSocket = RejectedSocket
window.fetch = async (input: RequestInfo | URL) => {
  const url = String(input)
  if (url.endsWith('/api/users/me')) return new Response('{}', { status: meStatus })
  return new Response('{}', { status: 200 })
}
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms))

try {
  const { useAuthStore } = await import('../src/stores/authStore')
  const { useWebSocketStore, setTokenGetter } = await import('../src/stores/websocketStore')
  // App.tsx wires this at startup; without it reconnects never happen.
  setTokenGetter(() => useAuthStore.getState().token)

  // 1. Revoked session: one attempt, then signed out and no reconnect.
  useAuthStore.setState({ user: { id: 'u', username: 'u' }, token: 'revoked', isAuthenticated: true })
  useWebSocketStore.getState().connect('revoked')
  await wait(4000)
  if (useAuthStore.getState().token !== null) throw new Error('revoked session was not signed out')
  if (sockets !== 1) throw new Error(`reconnected ${sockets - 1} time(s) after sign-out`)

  // 2. Server reachable and session fine (e.g. a blip): stay signed in, retry.
  sockets = 0
  meStatus = 200
  useAuthStore.setState({ user: { id: 'u', username: 'u' }, token: 'valid', isAuthenticated: true })
  useWebSocketStore.getState().connect('valid')
  await wait(4000)
  if (useAuthStore.getState().token !== 'valid') throw new Error('valid session was signed out')
  if (sockets < 2) throw new Error('did not reconnect after a transient failure')
  useWebSocketStore.getState().disconnect()

  result.textContent = 'PASS'
} catch (error) {
  result.textContent = `FAIL: ${error instanceof Error ? error.message : String(error)}`
}

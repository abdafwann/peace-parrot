import { createRoot } from 'react-dom/client'
import { flushSync } from 'react-dom'

const result = document.getElementById('result')!
const requests: { url: string; body: string; auth: string | null }[] = []
let reply = () => new Response(JSON.stringify({ error: { message: 'Current password is incorrect' } }), { status: 400 })
window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
  // config.ts probes /health on import; only API calls matter here.
  if (!String(input).includes('/api/')) return new Response('{}', { status: 200 })
  requests.push({ url: String(input), body: String(init?.body ?? ''), auth: new Headers(init?.headers).get('Authorization') })
  return reply()
}
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms))

function type(label: string, value: string) {
  const input = Array.from(document.querySelectorAll('label')).find((l) => l.textContent?.startsWith(label))?.querySelector('input')
  if (!input) throw new Error(`no input for ${label}`)
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
  flushSync(() => {
    setter.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}
const submit = () => document.querySelector('button[type="submit"]') as HTMLButtonElement
const text = () => document.body.textContent || ''

try {
  const { useAuthStore } = await import('../src/stores/authStore')
  const { ChangePasswordForm } = await import('../src/components/ChangePasswordForm')
  useAuthStore.setState({ user: { id: 'u', username: 'u' }, token: 'tok', isAuthenticated: true })
  const root = createRoot(document.getElementById('root')!)
  flushSync(() => root.render(<ChangePasswordForm />))

  if (!submit().disabled) throw new Error('submit enabled with empty fields')
  type('Current password', 'OldPassword1!')
  type('New password', 'NewPassword9!')
  type('Confirm new password', 'Different9!')
  if (!text().includes('Passwords do not match') || !submit().disabled) throw new Error('mismatch not blocked')

  type('Confirm new password', 'NewPassword9!')
  if (submit().disabled) throw new Error('submit disabled for a valid form')
  submit().click()
  await wait(200)
  if (requests.length !== 1) throw new Error(`sent ${requests.length} API requests: ${requests.map((r) => r.url).join(', ')}`)
  const sent = requests[0]
  if (!sent.url.endsWith('/api/auth/password') || sent.auth !== 'Bearer tok') throw new Error(`bad request ${sent.url} auth=${sent.auth}`)
  if (JSON.stringify(JSON.parse(sent.body)) !== JSON.stringify({ currentPassword: 'OldPassword1!', newPassword: 'NewPassword9!' })) throw new Error(`bad body ${sent.body}`)
  if (!text().includes('Current password is incorrect')) throw new Error('server error not shown')
  if (useAuthStore.getState().token !== 'tok') throw new Error('a 400 signed the user out')

  reply = () => new Response(null, { status: 204 })
  submit().click()
  await wait(200)
  if (!text().includes('Password changed')) throw new Error('success not shown')
  const values = Array.from(document.querySelectorAll('input')).map((i) => i.value)
  if (values.some((v) => v !== '')) throw new Error('fields not cleared after success')

  result.textContent = 'PASS'
} catch (error) {
  result.textContent = `FAIL: ${error instanceof Error ? error.message : String(error)}`
}

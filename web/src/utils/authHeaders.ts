// Endpoints used before signing in never carry the session token. Other
// /api/auth/ routes (logout, password) need it.
const PUBLIC_API_PATHS = ['/api/auth/login', '/api/auth/register', '/api/invites/validate/']

export function authenticatedRequestInit(path: string, init: RequestInit | undefined, token: string | null): RequestInit | undefined {
  if (!path.startsWith('/api/')) {
    return init
  }
  const safeInit: RequestInit = { ...init, redirect: 'error' }
  if (!token || PUBLIC_API_PATHS.some((prefix) => path.startsWith(prefix))) return safeInit
  const headers = new Headers(init?.headers)
  if (!headers.has('Authorization')) {
    headers.set('Authorization', `Bearer ${token}`)
  }
  return { ...safeInit, headers }
}

export function shouldClearSession(status: number, code: string | undefined): boolean {
  return status === 401 || (status === 403 && code === 'USER_BANNED')
}

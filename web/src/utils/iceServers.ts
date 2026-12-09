// ICE servers for voice come from the server, which can hand out short-lived
// TURN credentials. Public STUN is the fallback when that request fails.
export const FALLBACK_ICE_SERVERS: RTCIceServer[] = [
  { urls: 'stun:stun.l.google.com:19302' },
  { urls: 'stun:stun1.l.google.com:19302' },
]

const ICE_URL = /^(stun|stuns|turn|turns):/

export function parseIceServers(data: unknown): RTCIceServer[] {
  const list = (data as { iceServers?: unknown } | null)?.iceServers
  if (!Array.isArray(list)) return FALLBACK_ICE_SERVERS
  const servers: RTCIceServer[] = []
  for (const entry of list) {
    const urls = (entry as { urls?: unknown })?.urls
    const valid = (Array.isArray(urls) ? urls : [urls]).filter(
      (u): u is string => typeof u === 'string' && ICE_URL.test(u)
    )
    if (valid.length === 0) continue
    const { username, credential } = entry as { username?: unknown; credential?: unknown }
    servers.push({
      urls: valid,
      ...(typeof username === 'string' ? { username } : {}),
      ...(typeof credential === 'string' ? { credential } : {}),
    })
  }
  return servers.length > 0 ? servers : FALLBACK_ICE_SERVERS
}

export async function fetchIceServers(
  request: (path: string) => Promise<Response>
): Promise<RTCIceServer[]> {
  try {
    const res = await request('/api/voice/ice-servers')
    if (!res.ok) return FALLBACK_ICE_SERVERS
    return parseIceServers(await res.json())
  } catch {
    return FALLBACK_ICE_SERVERS
  }
}

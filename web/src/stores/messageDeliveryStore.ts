import { useAuthStore } from './authStore'
import { apiFetch, getApiBaseUrl } from '../utils/config'
import { createMessageDelivery } from '../utils/messageDelivery'

export const currentDeliverySession = () => JSON.stringify([getApiBaseUrl(), useAuthStore.getState().token])

export const messageDelivery = createMessageDelivery({
  current: (session) => Boolean(useAuthStore.getState().token) && session === currentDeliverySession(),
  post: (channelId, body) => apiFetch(`/api/channels/${encodeURIComponent(channelId)}/messages`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  }),
})

useAuthStore.subscribe((state, previous) => {
  if (state.token !== previous.token) messageDelivery.clear()
})
if (typeof window !== 'undefined') {
  window.addEventListener('api-base-url-changed', () => messageDelivery.clear())
}

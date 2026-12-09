export interface DeliveryAttachment {
  id: string
  url: string
  filename: string
  size: number
  type: string
  mimeType: string
}

export interface DeliveryMessage {
  requestId: string
  channelId: string
  authorId: string
  content: string
  attachments: DeliveryAttachment[]
  createdAt: string
  session: string
}

export interface DeliveryEntry extends DeliveryMessage {
  id: string
  status: 'sending' | 'failed' | 'sent'
}

export function createMessageDelivery(options: {
  current: (session: string) => boolean
  post: (channelId: string, body: Pick<DeliveryMessage, 'requestId' | 'content' | 'attachments'>) => Promise<Response>
}) {
  let entries: DeliveryEntry[] = []
  const subscribers = new Set<() => void>()
  const publish = (next: DeliveryEntry[]) => {
    entries = next
    subscribers.forEach((listener) => listener())
  }
  const update = (requestId: string, transform: (entry: DeliveryEntry) => DeliveryEntry) => {
    publish(entries.map((entry) => entry.requestId === requestId ? transform(entry) : entry))
  }
  const send = async (requestId: string) => {
    const entry = entries.find((item) => item.requestId === requestId)
    if (!entry || !options.current(entry.session)) return
    update(requestId, (item) => ({ ...item, status: 'sending' }))
    try {
      const response = await options.post(entry.channelId, { requestId: entry.requestId, content: entry.content, attachments: entry.attachments })
      if (!response.ok) throw new Error(`Message request failed: ${response.status}`)
      const result: { id: string; content?: string } = await response.json()
      if (!result.id) throw new Error('Message response missing ID')
      if (!options.current(entry.session)) return
      update(requestId, (item) => ({ ...item, id: result.id, content: result.content ?? item.content, status: 'sent' }))
    } catch {
      if (options.current(entry.session)) update(requestId, (item) => item.status === 'sent' ? item : { ...item, status: 'failed' })
    }
  }
  return {
    snapshot: () => entries,
    subscribe: (listener: () => void) => { subscribers.add(listener); return () => { subscribers.delete(listener) } },
    submit: async (message: DeliveryMessage) => {
      if (!options.current(message.session)) return
      publish([...entries, { ...message, id: message.requestId, status: 'sending' }])
      await send(message.requestId)
    },
    retry: async (requestId: string) => {
      if (entries.find((entry) => entry.requestId === requestId)?.status !== 'failed') return
      await send(requestId)
    },
    confirm: (requestId: string, authorId: string, id: string) => {
      update(requestId, (entry) => entry.authorId === authorId && options.current(entry.session) ? { ...entry, id, status: 'sent' } : entry)
    },
    clear: () => publish([]),
  }
}

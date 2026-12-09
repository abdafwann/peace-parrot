import { useEffect, useRef, useState, useCallback, useMemo, useSyncExternalStore, memo } from 'react'
import { useChannelStore } from '../stores/channelStore'
import { useAuthStore } from '../stores/authStore'
import { apiFetch, getApiBaseUrl, getOptimizedImageUrl } from '../utils/config'
import { useServerStore } from '../stores/serverStore'
import { useWebSocketStore, type WSMessage } from '../stores/websocketStore'
import { format } from 'date-fns'
import { Edit2, MoreHorizontal, FileText, Download } from 'lucide-react'
import { ReactionPicker, ReactionDisplay } from './ReactionPicker'
import { LinkPreviews } from './LinkPreview'
import { RoleBadge } from './RoleBadge'
import { ImageLightboxModal } from './ImageLightboxModal'
import { PrivateImage } from './PrivateImage'
import { useBlockStore } from '../stores/blockStore'
import { visibleMessages } from '../utils/blockBehavior'
import { PrivateAudio, PrivateLink, PrivateVideo } from './PrivateMedia'
import { useSettingsStore } from '../stores/settingsStore'
import { playSoundEffect, showDesktopNotification } from '../utils/soundEffects'
import { resolveMessageAuthor } from '../utils/messageAuthor'
import { createReactionSync } from '../utils/reactionSync'
import { toast } from '../stores/toastStore'
import { currentDeliverySession, messageDelivery } from '../stores/messageDeliveryStore'
import { mergeMessageHistory } from '../utils/messageHistory'

interface Reaction {
  emoji: string
  count: number
  reacted: boolean
}

export interface Attachment {
  id: string
  url: string
  filename: string
  size: number
  type: string
  mimeType: string
}

export interface Message {
  id: string
  channelId: string
  authorId: string
  authorName?: string
  authorAvatarUrl?: string
  content: string
  attachments?: Attachment[]
  createdAt: string
  editedAt?: string
  deletedAt?: string
  reactions?: Reaction[]
  deliveryStatus?: 'sending' | 'failed' | 'sent'
  requestId?: string
}

// Helper to safely parse any datetime format into local Date
function parseMessageDate(dateInput: string | Date | undefined): Date {
  if (!dateInput) return new Date()
  if (dateInput instanceof Date) return dateInput
  let str = String(dateInput).trim()
  if (!str.includes('Z') && !str.includes('+') && !str.includes('T')) {
    str = str.replace(' ', 'T') + 'Z'
  }
  const d = new Date(str)
  return isNaN(d.getTime()) ? new Date() : d
}

function formatMessageTime(dateInput: string | Date | undefined): string {
  try {
    const date = parseMessageDate(dateInput)
    const now = new Date()
    const isToday = date.toDateString() === now.toDateString()

    const yesterday = new Date(now)
    yesterday.setDate(yesterday.getDate() - 1)
    const isYesterday = date.toDateString() === yesterday.toDateString()

    const clock = format(date, 'HH:mm') // e.g. 21:35 or 13:49

    if (isToday) {
      return clock
    } else if (isYesterday) {
      return `Yesterday at ${clock}`
    } else {
      return `${format(date, 'dd/MM/yyyy')} ${clock}`
    }
  } catch {
    return ''
  }
}

export function MessageList() {
  const blocked = useBlockStore((state) => state.blocked)
  const currentToken = useAuthStore((state) => state.token)
  const blocksLoaded = useBlockStore((state) => state.loaded && state.sessionToken === currentToken)
  const blocksError = useBlockStore((state) => state.error)
  const activeChannelId = useChannelStore((s) => s.activeChannelId)
  const serverUrl = getApiBaseUrl()
  const bottomRef = useRef<HTMLDivElement>(null)
  const [messages, setMessages] = useState<Message[]>([])
  const deliveryEntries = useSyncExternalStore(messageDelivery.subscribe, messageDelivery.snapshot)
  const syncReaction = useMemo(() => createReactionSync({
    fetch: (id) => apiFetch(`/api/messages/${encodeURIComponent(id)}/reactions`),
    current: () => currentToken !== null && useAuthStore.getState().token === currentToken && useChannelStore.getState().activeChannelId === activeChannelId && getApiBaseUrl() === serverUrl,
    apply: (id, reactions) => setMessages((previous) => previous.map((msg) => msg.id === id ? { ...msg, reactions } : msg)),
  }), [activeChannelId, currentToken, serverUrl])
  const refreshReaction = useCallback((id: string) => {
    const userId = useAuthStore.getState().user?.id
    if (userId) void syncReaction(id, userId).catch(() => toast.error('Failed to refresh reactions'))
  }, [syncReaction])
  const [loading, setLoading] = useState(true)
  const [usersMap, setUsersMap] = useState<Record<string, any>>({})
  const usersMapRef = useRef<Record<string, any>>({})
  const usersRevision = useRef(0)
  useEffect(() => {
    usersMapRef.current = usersMap
  }, [usersMap])
  const roles = useServerStore((state) => state.roles)
  const fetchRoles = useServerStore((state) => state.fetchRoles)
  const subscribe = useWebSocketStore((s) => s.subscribe)
  const subscribeChannel = useWebSocketStore((s) => s.subscribeChannel)

  const [lightboxImage, setLightboxImage] = useState<{ url: string; filename?: string } | null>(null)

  // Fetch roles and registered users map
  const fetchUsers = () => {
    const revision = usersRevision.current
    apiFetch('/api/users')
      .then((r) => r.json())
      .then((list) => {
        if (revision === usersRevision.current && Array.isArray(list)) {
          const map: Record<string, any> = {}
          list.forEach((u: any) => {
            if (u.id) map[u.id] = u
            if (u.username) map[u.username.toLowerCase()] = u
          })
          setUsersMap(map)
        }
      })
      .catch(() => {})
  }

  useEffect(() => {
    fetchRoles()
    fetchUsers()
  }, [])

  // Subscribe to channel when active channel changes
  useEffect(() => {
    if (!activeChannelId) return

    // Send channel_join to subscribe to broadcasts
    subscribeChannel(activeChannelId)
  }, [activeChannelId, subscribeChannel])

  // Fetch messages
  useEffect(() => {
    if (!activeChannelId) return
    let active = true
    const isCurrent = () => active && useAuthStore.getState().token === currentToken && useChannelStore.getState().activeChannelId === activeChannelId && getApiBaseUrl() === serverUrl
    setMessages([])
    setLoading(true)

    apiFetch(`/api/channels/${activeChannelId}/messages?limit=50`)
      .then((res) => res.json())
      .then((data) => {
        if (!isCurrent()) return
        if (Array.isArray(data)) {
          const normalized: Message[] = data.map((item: any) => {
            const authorObj = item.authorId ? usersMapRef.current[item.authorId] : undefined
            return {
              id: item.id,
              channelId: item.channelId || item.channel_id,
              authorId: item.authorId || item.author_id,
              authorName: item.authorName || item.author_name || authorObj?.displayName || authorObj?.username,
              authorAvatarUrl: item.authorAvatarUrl || item.author_avatar_url || authorObj?.avatarUrl,
              content: item.content,
              attachments: item.attachments || [],
              createdAt: item.createdAt || item.created_at || new Date().toISOString(),
              editedAt: item.editedAt || item.edited_at,
              deletedAt: item.deletedAt || item.deleted_at,
              reactions: item.reactions || [],
            }
          })
          // Filter out any duplicates and reverse so oldest messages are at top
          const seen = new Set<string>()
          const unique = normalized.filter((m) => {
            if (seen.has(m.id)) return false
            seen.add(m.id)
            return true
          })
          setMessages((live) => mergeMessageHistory(unique.reverse(), live))
        } else {
          setMessages([])
        }
        setLoading(false)
      })
      .catch((err) => {
        if (!isCurrent()) return
        console.error(err)
        setLoading(false)
      })
    return () => { active = false }
  }, [activeChannelId, currentToken, serverUrl])

  // Subscribe to WebSocket messages
  useEffect(() => {
    const unsubscribe = subscribe((message: WSMessage) => {
      if (message.type === 'presence_sync' || message.type === 'user_presence' || message.type === 'user_role_updated') {
        fetchUsers()
      }

      if (message.type === 'user_profile_updated') {
        const profile = message.payload as { id?: string; username?: string }
        if (profile.id) {
          usersRevision.current++
          setUsersMap((previous) => ({ ...previous, [profile.id!]: profile, ...(profile.username ? { [profile.username.toLowerCase()]: profile } : {}) }))
          fetchUsers()
        }
      }

      if (message.type === 'message') {
        const payload = (message.payload || {}) as Record<string, any>
        const nested = payload.message as Record<string, any> | undefined

        const channelId = (payload.channelId || message.channelId || nested?.channelId) as string
        const id = (nested?.id || payload.id) as string
        const authorId = (nested?.authorId || payload.authorId) as string
        const requestId = (nested?.requestId || payload.requestId) as string | undefined
        if (requestId && authorId && id) messageDelivery.confirm(requestId, authorId, id)
        const authorObj = authorId ? usersMapRef.current[authorId] : undefined
        const authorName = (nested?.authorName || payload.authorName || authorObj?.displayName || authorObj?.username) as string | undefined
        const authorAvatarUrl = (nested?.authorAvatarUrl || payload.authorAvatarUrl || nested?.author_avatar_url || payload.author_avatar_url || authorObj?.avatarUrl) as string | undefined
        const content = (nested?.content || payload.content) as string
        const attachments = (nested?.attachments || payload.attachments || []) as Attachment[]
        const createdAt = (nested?.createdAt || payload.createdAt || new Date().toISOString()) as string

        if (channelId === activeChannelId && id) {
          const currentUserId = useAuthStore.getState().user?.id
          if (authorId && authorId !== currentUserId) {
            playSoundEffect('message')
            showDesktopNotification(authorName || 'PeaceParrot', { body: content || 'New message' })
          }

          const newMessage: Message = {
            id,
            channelId,
            authorId: authorId || '',
            authorName,
            authorAvatarUrl,
            content: content || '',
            attachments,
            createdAt,
          }
          setMessages((prev) => {
            if (prev.some((m) => m.id === id)) return prev
            return [...prev, newMessage]
          })
        }
      }

      if (message.type === 'message_edit') {
        const payload = (message.payload || {}) as Record<string, any>
        const channelId = (payload.channelId || message.channelId) as string
        const messageId = (payload.id || payload.messageId) as string
        const content = payload.content as string

        if (channelId === activeChannelId && messageId) {
          setMessages((prev) =>
            prev.map((msg) =>
              msg.id === messageId
                ? { ...msg, content, editedAt: new Date().toISOString() }
                : msg
            )
          )
        }
      }

      if (message.type === 'message_delete') {
        const payload = (message.payload || {}) as Record<string, any>
        const channelId = (payload.channelId || message.channelId) as string
        const messageId = (payload.id || payload.messageId) as string

        if (channelId === activeChannelId && messageId) {
          setMessages((prev) =>
            prev.map((msg) =>
              msg.id === messageId
                ? { ...msg, deletedAt: new Date().toISOString() }
                : msg
            )
          )
        }
      }

      if (message.type === 'reaction_changed') {
        const payload = (message.payload || {}) as { channelId?: string; messageId?: string }
        if (payload.channelId === activeChannelId && payload.messageId) refreshReaction(payload.messageId)
      }

      if (message.type === 'user_role_updated') {
        const payload = (message.payload || {}) as { userId?: string; role?: string }
        if (payload.userId && payload.role) {
          setUsersMap((prev) => {
            const next = { ...prev }
            if (next[payload.userId!]) {
              next[payload.userId!] = { ...next[payload.userId!], role: payload.role }
            }
            for (const key of Object.keys(next)) {
              if (next[key]?.id === payload.userId) {
                next[key] = { ...next[key], role: payload.role }
              }
            }
            return next
          })
        }
      }

      if (
        message.type === 'role_created' ||
        message.type === 'role_updated' ||
        message.type === 'role_deleted' ||
        message.type === 'server_settings_updated'
      ) {
        fetchRoles()
      }
    })

    return unsubscribe
  }, [activeChannelId, subscribe, fetchRoles, refreshReaction])

  // Auto-scroll to bottom
  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [messages.length])

  const handleOpenLightbox = useCallback((url: string, filename?: string) => {
    setLightboxImage({ url, filename })
  }, [])

  const messageIds = new Set(messages.map((message) => message.id))
  const pendingMessages: Message[] = deliveryEntries
    .filter((entry) => entry.session === currentDeliverySession() && entry.channelId === activeChannelId && !messageIds.has(entry.id))
    .map((entry) => ({ ...entry, deliveryStatus: entry.status }))
  const shownMessages = visibleMessages([...messages, ...pendingMessages], blocked, blocksLoaded)
  if (!activeChannelId) {
    return (
      <div className="flex-1 flex items-center justify-center text-[var(--color-text-muted)]">
        <p>Select a channel to view messages</p>
      </div>
    )
  }

  if (loading) {
    return (
      <div className="flex-1 flex items-center justify-center">
        <div className="animate-pulse text-[var(--color-text-muted)]">Loading messages...</div>
      </div>
    )
  }

  if (!blocksLoaded) return <div className="flex-1 flex items-center justify-center text-sm text-slate-400">{blocksError ? <span>Could not load blocked users. <button className="text-emerald-400 underline" onClick={() => void useBlockStore.getState().fetchBlocks()}>Retry</button></span> : 'Loading blocked users…'}</div>

  return (
    <>
      {/* Messages */}
      <div className="flex-1 overflow-y-auto px-4 py-4">
        {shownMessages.length === 0 ? (
          <div className="h-full flex items-center justify-center">
            <div className="text-center">
              <p className="text-lg mb-2 text-[var(--color-text-secondary)]">No messages yet</p>
              <p className="text-sm text-[var(--color-text-muted)]">Be the first to say something! 👋</p>
            </div>
          </div>
        ) : (
          <>
            {shownMessages.map((msg, index) => {
              const prevMsg = shownMessages[index - 1]
              let isStacked = false

              if (prevMsg && !msg.deletedAt && !prevMsg.deletedAt) {
                const isSameAuthor =
                  (msg.authorId && prevMsg.authorId && msg.authorId === prevMsg.authorId) ||
                  (msg.authorName && prevMsg.authorName && msg.authorName === prevMsg.authorName)

                const currTime = parseMessageDate(msg.createdAt).getTime()
                const prevTime = parseMessageDate(prevMsg.createdAt).getTime()
                const diffMinutes = (currTime - prevTime) / (1000 * 60)

                const isSameDay =
                  parseMessageDate(msg.createdAt).toDateString() ===
                  parseMessageDate(prevMsg.createdAt).toDateString()

                // Stack if same author, under 10 minutes, and same day
                if (isSameAuthor && diffMinutes >= 0 && diffMinutes < 10 && isSameDay) {
                  isStacked = true
                }
              }

              return (
                <MessageItem
                  key={msg.id}
                  message={msg}
                  usersMap={usersMap}
                  roles={roles}
                  isStacked={isStacked}
                  onOpenLightbox={handleOpenLightbox}
                  onRefreshReactions={refreshReaction}
                />
              )
            })}
            <div ref={bottomRef} />
          </>
        )}
      </div>

      {/* Lightbox Modal */}
      <ImageLightboxModal
        isOpen={Boolean(lightboxImage)}
        imageUrl={lightboxImage?.url || ''}
        filename={lightboxImage?.filename}
        onClose={() => setLightboxImage(null)}
      />
    </>
  )
}

const MessageItem = memo(function MessageItem({
  message,
  usersMap,
  roles,
  isStacked = false,
  onOpenLightbox,
  onRefreshReactions,
}: {
  message: Message
  usersMap: Record<string, any>
  roles: any[]
  isStacked?: boolean
  onOpenLightbox: (url: string, filename?: string) => void
  onRefreshReactions: (messageId: string) => void
}) {
  const [editing, setEditing] = useState(false)
  const [content, setContent] = useState(message.content)
  const [showMenu, setShowMenu] = useState(false)
  const [showReactionPicker, setShowReactionPicker] = useState(false)
  const [reacting, setReacting] = useState(false)
  const currentUserId = useAuthStore((s) => s.user?.id)
  const isOwn = message.authorId === currentUserId
  const reactions = message.reactions || []

  // Resolve author role and role badge
  const authorUser =
    usersMap[message.authorId] ||
    (message.authorName ? usersMap[message.authorName.toLowerCase()] : null)
  const author = resolveMessageAuthor(message, authorUser)
  const roleName = authorUser?.role || 'Member'
  const userRole =
    roles.find(
      (r) => r.name?.toLowerCase() === roleName?.toLowerCase() || r.id === roleName
    ) ||
    (roleName?.toLowerCase() === 'admin'
      ? { name: 'Admin', color: '#f0b232', iconUrl: '👑' }
      : roleName?.toLowerCase() === 'moderator'
      ? { name: 'Moderator', color: '#23a559', iconUrl: '🛡️' }
      : null)

  const formattedTime = formatMessageTime(message.createdAt)

  const shortTime = (() => {
    try {
      const date = parseMessageDate(message.createdAt)
      return format(date, 'HH:mm')
    } catch {
      return ''
    }
  })()

  const handleAddReaction = async (emoji: string) => {
    if (reacting) return
    setReacting(true)
    try {
      const res = await apiFetch(`/api/messages/${message.id}/reactions`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ emoji }),
      })
      if (!res.ok) {
        throw new Error(`Failed to add reaction: ${res.statusText}`)
      }
      onRefreshReactions(message.id)
    } catch (err) {
      console.error('Failed to add reaction:', err)
      toast.error('Failed to add reaction')
      onRefreshReactions(message.id)
    } finally {
      setReacting(false)
    }
  }

  const handleRemoveReaction = async (emoji: string) => {
    if (reacting) return
    setReacting(true)
    try {
      const res = await apiFetch(`/api/messages/${message.id}/reactions/${encodeURIComponent(emoji)}`, {
        method: 'DELETE',
      })
      if (!res.ok) {
        throw new Error(`Failed to remove reaction: ${res.statusText}`)
      }
      onRefreshReactions(message.id)
    } catch (err) {
      console.error('Failed to remove reaction:', err)
      toast.error('Failed to remove reaction')
      onRefreshReactions(message.id)
    } finally {
      setReacting(false)
    }
  }

  const handleToggleReaction = (emoji: string) => {
    const reaction = reactions.find((r) => r.emoji === emoji)
    if (reaction?.reacted) {
      handleRemoveReaction(emoji)
    } else {
      handleAddReaction(emoji)
    }
  }

  const handleSave = async (e?: React.FormEvent) => {
    if (e) e.preventDefault()
    const trimmed = content.trim()
    if (!trimmed || trimmed === message.content) {
      setEditing(false)
      return
    }

    try {
      const res = await apiFetch(`/api/messages/${message.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: trimmed }),
      })
      if (!res.ok) {
        throw new Error(`Failed to save message edit: ${res.statusText}`)
      }
      setEditing(false)
    } catch (err) {
      console.error('Failed to save message edit:', err)
    }
  }

  const chatDisplayMode = useSettingsStore((s) => s.chatDisplayMode)

  if (message.deletedAt) {
    return (
      <div className="py-1 px-3 text-sm italic text-[var(--color-text-muted)]">
        Message was deleted
      </div>
    )
  }

  const isCompact = chatDisplayMode === 'compact'

  return (
    <div
      className={`group rounded-lg hover:bg-[var(--color-bg-hover)] transition-colors message-appear relative ${
        isStacked ? 'py-0.5 px-2 -mt-0.5' : isCompact ? 'py-1 px-2 mt-2' : 'py-2 px-2 mt-3'
      }`}
    >
      <div className="flex gap-3 items-start">
        {/* Left Gutter: Avatar (if not stacked) OR Timestamp on left (if stacked) */}
        {!isCompact && (
          <div className="w-10 shrink-0 flex items-center justify-center">
            {isStacked ? (
              <span className="text-[10px] text-[var(--color-text-muted)] text-right w-full pr-1 select-none opacity-0 group-hover:opacity-100 transition-opacity font-mono">
                {shortTime}
              </span>
            ) : (
              <div
                className="w-10 h-10 rounded-full shrink-0 flex items-center justify-center text-sm font-semibold text-white overflow-hidden shadow-sm"
                style={{
                  background: author.avatarUrl
                    ? 'transparent'
                    : 'linear-gradient(135deg, var(--color-brand), var(--color-parrot-cyan))',
                }}
              >
                {author.avatarUrl ? (
                  <PrivateImage
                    src={getOptimizedImageUrl(author.avatarUrl, 80, 80)}
                    alt={author.name}
                    loading="lazy"
                    decoding="async"
                    className="w-full h-full object-cover"
                  />
                ) : (
                  author.name[0].toUpperCase()
                )}
              </div>
            )}
          </div>
        )}

        {/* Content */}
        <div className="flex-1 min-w-0">
          {/* Header: name + role badge + timestamp (Only rendered on the first message of a stack) */}
          {!isStacked && (
            <div className={`flex items-baseline gap-1.5 flex-wrap ${isCompact ? 'inline mr-2' : 'mb-1'}`}>
              <span
                className="font-semibold text-sm cursor-pointer hover:underline leading-snug"
                style={{ color: userRole?.color || 'var(--color-text-primary)' }}
              >
                {author.name}
              </span>
              {userRole && <RoleBadge role={userRole} roleName={roleName} className="self-center" />}
              <span className="text-[11px] text-[var(--color-text-muted)] leading-snug">
                {formattedTime}
              </span>
              {message.editedAt && (
                <span className="text-[11px] text-[var(--color-text-muted)] leading-snug">(edited)</span>
              )}
            </div>
          )}

          {/* Message body */}
          {editing ? (
            <form onSubmit={handleSave} className="flex gap-2 mt-1">
              <input
                value={content}
                onChange={(e) => setContent(e.target.value)}
                className="input flex-1 py-1"
                autoFocus
              />
              <button type="submit" className="btn btn-primary py-1 px-3 text-sm">Save</button>
              <button type="button" onClick={() => setEditing(false)} className="btn btn-ghost py-1 px-3 text-sm">Cancel</button>
            </form>
          ) : (
            <>
              {/* Message text */}
              {message.content && (
                <span className={`text-[var(--color-text-primary)] text-sm break-words whitespace-pre-wrap leading-relaxed ${isCompact ? 'inline' : 'block'}`}>
                  {message.content}
                </span>
              )}

              {/* Attachments (Images, Audio, Video, Files) */}
              {message.attachments && message.attachments.length > 0 && (
                <div className="mt-2 flex flex-wrap gap-2.5 max-w-2xl">
                  {message.attachments.map((att) => {
                    const isImg = att.type === 'image' || att.mimeType?.startsWith('image/')
                    const isAudio = att.type === 'audio' || att.mimeType?.startsWith('audio/')
                    const isVideo = att.type === 'video' || att.mimeType?.startsWith('video/')

                    if (isImg) {
                      return (
                        <div
                          key={att.id}
                          onClick={() => onOpenLightbox(att.url, att.filename)}
                          className="relative rounded-2xl overflow-hidden cursor-pointer group bg-black/20 max-w-sm max-h-80 border border-[var(--color-border-default)] hover:border-[var(--color-brand)] transition-all shadow-md"
                        >
                          <PrivateImage
                            src={att.url}
                            alt={att.filename}
                            className="w-auto h-auto max-h-72 object-contain group-hover:scale-[1.02] transition-transform duration-200"
                            loading="lazy"
                          />
                        </div>
                      )
                    }

                    if (isAudio) {
                      return (
                        <div
                          key={att.id}
                          className="p-3 rounded-2xl bg-[var(--color-bg-secondary)] border border-[var(--color-border-default)] w-full max-w-md shadow-sm"
                        >
                          <div className="text-xs font-semibold mb-1.5 truncate text-[var(--color-text-primary)]">
                            {att.filename}
                          </div>
                          <PrivateAudio controls src={att.url} className="w-full h-8" />
                        </div>
                      )
                    }

                    if (isVideo) {
                      return (
                        <div
                          key={att.id}
                          className="rounded-2xl overflow-hidden max-w-md bg-black border border-[var(--color-border-default)] shadow-md"
                        >
                          <PrivateVideo controls src={att.url} className="w-full max-h-80" />
                        </div>
                      )
                    }

                    return (
                      <PrivateLink
                        key={att.id}
                        href={att.url}
                        download={att.filename}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="flex items-center gap-3 p-3 rounded-2xl bg-[var(--color-bg-secondary)] hover:bg-[var(--color-bg-hover)] border border-[var(--color-border-default)] text-[var(--color-text-primary)] transition-all max-w-xs group shadow-sm"
                      >
                        <div className="w-10 h-10 rounded-xl bg-[var(--color-brand)]/15 text-[var(--color-brand)] flex items-center justify-center shrink-0">
                          <FileText size={20} />
                        </div>
                        <div className="flex-1 min-w-0">
                          <div className="text-xs font-semibold truncate group-hover:underline">
                            {att.filename}
                          </div>
                          <div className="text-[10px] text-[var(--color-text-muted)]">
                            {(att.size / 1024).toFixed(0)} KB
                          </div>
                        </div>
                        <Download size={16} className="text-[var(--color-text-muted)] group-hover:text-[var(--color-brand)] shrink-0" />
                      </PrivateLink>
                    )
                  })}
                </div>
              )}

              {/* Link Previews */}
              {message.content && <LinkPreviews content={message.content} />}
            </>
          )}

          {/* Reactions - only show if there are actual reactions */}
          {message.deliveryStatus === 'sending' && <div className="text-xs text-[var(--color-text-muted)]">Sending…</div>}
          {message.deliveryStatus === 'failed' && (
            <div className="text-xs text-red-400" role="status">
              Not confirmed.{' '}
              <button type="button" className="underline" onClick={() => message.requestId && void messageDelivery.retry(message.requestId)}>
                Retry
              </button>
            </div>
          )}
          {reactions.length > 0 && (
            <div className="mt-1 relative">
              <ReactionDisplay
                reactions={reactions}
                onToggle={handleToggleReaction}
                onOpenPicker={() => setShowReactionPicker(true)}
              />
            </div>
          )}

          {showReactionPicker && (
            <div className="relative">
              <ReactionPicker
                reactions={reactions}
                onAddReaction={handleAddReaction}
                onRemoveReaction={handleRemoveReaction}
                onClose={() => setShowReactionPicker(false)}
              />
            </div>
          )}
        </div>

        {/* Action buttons */}
        {(!message.deliveryStatus || message.deliveryStatus === 'sent') && <div className="opacity-0 group-hover:opacity-100 flex items-start gap-1 transition-opacity">
          <button
            onClick={() => setShowReactionPicker(!showReactionPicker)}
            className="p-1.5 rounded hover:bg-[var(--color-bg-active)] transition-colors"
            title="Add reaction"
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="text-[var(--color-text-muted)]">
              <circle cx="12" cy="12" r="10"/>
              <path d="M8 14s1.5 2 4 2 4-2 4-2"/>
              <line x1="9" y1="9" x2="9.01" y2="9"/>
              <line x1="15" y1="9" x2="15.01" y2="9"/>
            </svg>
          </button>

          <button
            onClick={() => setShowMenu(!showMenu)}
            className="p-1.5 rounded hover:bg-[var(--color-bg-active)] transition-colors"
            title="More actions"
          >
            <MoreHorizontal size={16} className="text-[var(--color-text-muted)]" />
          </button>

          {isOwn && (
            <button
              onClick={() => setEditing(true)}
              className="p-1.5 rounded hover:bg-[var(--color-bg-active)] transition-colors"
              title="Edit message"
            >
              <Edit2 size={16} className="text-[var(--color-text-muted)]" />
            </button>
          )}
        </div>}
      </div>
    </div>
  )
})

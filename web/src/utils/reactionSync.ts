export interface ReactionSummary {
  emoji: string
  count: number
  reacted: boolean
}

export function createReactionSync(options: {
  fetch: (messageId: string) => Promise<Response>
  current: () => boolean
  apply: (messageId: string, reactions: ReactionSummary[]) => void
}) {
  const revisions = new Map<string, number>()
  return async (messageId: string, userId: string): Promise<void> => {
    const revision = (revisions.get(messageId) ?? 0) + 1
    revisions.set(messageId, revision)
    const response = await options.fetch(messageId)
    if (!response.ok) throw new Error('Failed to load reactions')
    const data: Array<{ emoji: string; count: number; users: Array<{ id: string }> }> = await response.json()
    if (!options.current() || revisions.get(messageId) !== revision) return
    options.apply(messageId, data.map((item) => ({
      emoji: item.emoji,
      count: item.count,
      reacted: item.users.some((user) => user.id === userId),
    })))
  }
}

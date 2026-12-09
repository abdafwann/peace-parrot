export function mergeMessageHistory<T extends { id: string }>(history: T[], live: T[]): T[] {
  const seen = new Set(history.map((message) => message.id))
  return [...history, ...live.filter((message) => !seen.has(message.id))]
}

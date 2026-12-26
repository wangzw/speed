/** One in-memory landing confirmation handed from one page to the next. */

const notices = new Map<string, string>()

/** Stores a landing confirmation under `key`, replacing any unread one. */
export function setLandingNotice(key: string, message: string): void {
  notices.set(key, message)
}

/** Returns the landing confirmation under `key` and clears it, or null when none. */
export function takeLandingNotice(key: string): string | null {
  const message = notices.get(key)
  if (message === undefined) {
    return null
  }
  notices.delete(key)
  return message
}

/** Preserve a pending operation through a product namespace upgrade on the same origin. */
export function readPendingAdminOperation(storage: Storage | undefined, key: string): string | null {
  if (!storage) return null
  const current = storage.getItem(key)
  if (current !== null) return current
  const scope = key.slice(key.indexOf(':'))
  if (!scope.startsWith(':admin:')) return null
  for (let index = 0; index < storage.length; index++) {
    const prior = storage.key(index)
    if (!prior || prior === key || prior.slice(prior.indexOf(':')) !== scope) continue
    const value = storage.getItem(prior)
    if (value !== null) {
      storage.setItem(key, value)
      storage.removeItem(prior)
      return value
    }
  }
  return null
}

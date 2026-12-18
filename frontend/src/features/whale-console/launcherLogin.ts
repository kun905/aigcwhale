// Only carry a canonical same-site signed challenge across a forced sign-in.
// The API verifies the signature, lifetime, and logged-in user's approval.
// The separate exchange secret never enters the browser.
const returnPath = /^\/launcher\?ticket=[0-9a-f]{64}\.\d{10}\.[A-Za-z0-9_-]{43}(?:&desktop=1)?$/

export function launcherReturnPath(path: unknown): string | undefined {
  if (typeof path !== 'string' || path.length > 160 || /[\r\n]/.test(path)) return
  return returnPath.test(path) ? path : undefined
}

export function isEmbeddedLauncher(path: unknown): boolean {
  return launcherReturnPath(path)?.endsWith('&desktop=1') ?? false
}

export function loginAfterExpiry(location: Pick<Location, 'pathname' | 'search'>): string {
  const target = launcherReturnPath(location.pathname + location.search)
  return target ? '/login?redirect=' + encodeURIComponent(target) : '/login'
}

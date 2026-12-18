import { describe, expect, it } from 'vitest'
import { isEmbeddedLauncher, launcherReturnPath, loginAfterExpiry } from '../launcherLogin'

const ticket = 'a'.repeat(64) + '.1800000000.' + 'B'.repeat(43)
const browser = '/launcher?ticket=' + ticket
const embedded = browser + '&desktop=1'

describe('return to the same device authorization', () => {
  it.each([browser, embedded])('keeps only the expected launcher route through reauthentication', path => {
    const login = new URL(loginAfterExpiry(new URL(path, 'https://example.test')), 'https://example.test')
    expect(login.pathname).toBe('/login')
    expect(login.searchParams.get('redirect')).toBe(path)
    expect(launcherReturnPath(path)).toBe(path)
    expect(isEmbeddedLauncher(path)).toBe(path === embedded)
  })
  it.each([null, [embedded], '/launcher', 'https://example.test' + embedded, '/' + embedded,
    browser + '&ticket=' + ticket, embedded + '#extra', embedded + '\n', '/launcher?ticket=malformed&desktop=1',
    browser + '&redirect=/admin', '/login?redirect=' + embedded])('does not forward extra input', path => {
    expect(launcherReturnPath(path)).toBeUndefined()
    expect(isEmbeddedLauncher(path)).toBe(false)
  })
  it('continues using the ordinary sign-in for other expired pages', () => {
    expect(loginAfterExpiry({ pathname: '/keys', search: '?anything=test' })).toBe('/login')
  })
})

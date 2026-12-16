import { computed, inject, provide, ref, watch, type ComputedRef, type InjectionKey } from 'vue'
import type { useAuthStore } from '@/stores/auth'

type Identity = Pick<ReturnType<typeof useAuthStore>, 'isAuthenticated' | 'isAdmin' | 'user' | 'confirmedConsoleId'>
interface ConsoleMode {
  allowed: ComputedRef<boolean>
  enabled: ComputedRef<boolean>
  toggle: () => void
}

const modeKey: InjectionKey<ConsoleMode> = Symbol('whale-console')
const inactive = computed(() => false)
const classic: ConsoleMode = { allowed: inactive, enabled: inactive, toggle: () => {} }

export function createConsoleMode(auth: Identity): ConsoleMode {
  const preferenceKey = computed(() => {
    const id = auth.user?.id
    if (!id || !auth.isAuthenticated || id !== auth.confirmedConsoleId) return null
    return auth.isAdmin ? `aiwhale.console.v1.admin.${id}` : `aiwhale.console.v1.user.${id}`
  })
  const allowed = computed(() => preferenceKey.value !== null)
  const optedIn = ref(false)
  const enabled = computed(() => allowed.value && optedIn.value)

  watch(preferenceKey, key => {
    optedIn.value = false
    if (key === null) return
    try {
      optedIn.value = localStorage.getItem(key) === 'modern'
    } catch {
      // Private browsing can block persistence. The switch still works in memory.
    }
  }, { immediate: true, flush: 'sync' })

  function toggle() {
    const key = preferenceKey.value
    if (key === null) return
    optedIn.value = !optedIn.value
    try {
      if (optedIn.value) localStorage.setItem(key, 'modern')
      else localStorage.removeItem(key)
    } catch {
      // Retain the in-memory choice for this tab.
    }
  }
  return { allowed, enabled, toggle }
}

export function provideWhaleConsole(auth: Identity) {
  provide(modeKey, createConsoleMode(auth))
}

export function useWhaleConsole() {
  return inject(modeKey, classic)
}

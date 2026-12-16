import { computed, inject, provide, ref, watch, type ComputedRef, type InjectionKey } from 'vue'
import type { useAuthStore } from '@/stores/auth'

type Identity = Pick<ReturnType<typeof useAuthStore>, 'isAuthenticated' | 'isAdmin' | 'user' | 'confirmedAdminId'>
interface ConsoleMode {
  allowed: ComputedRef<boolean>
  enabled: ComputedRef<boolean>
  toggle: () => void
}

const modeKey: InjectionKey<ConsoleMode> = Symbol('whale-console')
const inactive = computed(() => false)
const classic: ConsoleMode = { allowed: inactive, enabled: inactive, toggle: () => {} }

export function createConsoleMode(auth: Identity): ConsoleMode {
  const accountId = computed(() => {
    const id = auth.user?.id
    return id && auth.isAuthenticated && auth.isAdmin && auth.user?.role === 'admin' &&
      id === auth.confirmedAdminId ? id : null
  })
  const allowed = computed(() => accountId.value !== null)
  const optedIn = ref(false)
  const enabled = computed(() => allowed.value && optedIn.value)
  const preference = (id: number) => `aiwhale.console.v1.admin.${id}`

  watch(accountId, id => {
    optedIn.value = false
    if (id === null) return
    try {
      optedIn.value = localStorage.getItem(preference(id)) === 'modern'
    } catch {
      // Private browsing can block persistence. The switch still works in memory.
    }
  }, { immediate: true, flush: 'sync' })

  function toggle() {
    const id = accountId.value
    if (id === null) return
    optedIn.value = !optedIn.value
    try {
      if (optedIn.value) localStorage.setItem(preference(id), 'modern')
      else localStorage.removeItem(preference(id))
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

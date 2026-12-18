import { computed, inject, provide, type ComputedRef, type InjectionKey } from 'vue'
import type { useAuthStore } from '@/stores/auth'

type Identity = Pick<ReturnType<typeof useAuthStore>, 'isAuthenticated' | 'user'>
interface ConsoleMode {
  enabled: ComputedRef<boolean>
}

const modeKey: InjectionKey<ConsoleMode> = Symbol('whale-console')
const inactive: ConsoleMode = { enabled: computed(() => false) }

export function createConsoleMode(auth: Identity): ConsoleMode {
  // Apply the theme during session restoration. Account data still requires confirmation.
  return { enabled: computed(() => auth.isAuthenticated && auth.user?.status === 'active') }
}

export function provideWhaleConsole(auth: Identity) {
  provide(modeKey, createConsoleMode(auth))
}

export function useWhaleConsole() {
  return inject(modeKey, inactive)
}

// Distribution charts use canvas, so CSS variables alone cannot theme their datasets.
export function useChartPalette(classic: string[]) {
  const { enabled } = useWhaleConsole()
  const muted = [
    '#254442', '#489487', '#a3d1c5', '#a7aaad', '#6b859a', '#c99c66',
    '#668b72', '#c48178', '#728eab', '#dcc79a', '#87967b', '#9b8780'
  ]
  return computed(() => enabled.value ? muted : classic)
}

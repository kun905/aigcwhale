<template>
  <div
    class="min-h-screen"
    :class="[enabled ? 'wh-console' : 'bg-gray-50 dark:bg-dark-950', { 'wh-drawer-open': enabled && appStore.mobileOpen }]"
  >
    <!-- Background Decoration -->
    <div v-if="!enabled" class="pointer-events-none fixed inset-0 bg-mesh-gradient"></div>

    <!-- Sidebar -->
    <AppSidebar ref="sidebar" />

    <!-- Main Content Area -->
    <div
      class="relative min-h-screen transition-all duration-300"
      :inert="enabled && appStore.mobileOpen"
      :class="enabled ? 'wh-stage' : (sidebarCollapsed ? 'lg:ml-[72px]' : 'lg:ml-64')"
    >
      <!-- Header -->
      <AppHeader :switch-locked="switchLocked" @theme="sidebar?.toggleTheme()" />

      <!-- Main Content -->
      <main :class="enabled ? 'wh-content' : 'p-4 md:p-6 lg:p-8'">
        <WhaleSection v-if="enabled" />
        <slot />
      </main>
    </div>
  </div>
</template>

<script setup lang="ts">
import '@/styles/onboarding.css'
import { computed, defineAsyncComponent, nextTick, onMounted, ref, watch } from 'vue'
import { useEventListener } from '@vueuse/core'
import { useWhaleConsole } from '@/features/whale-console/useWhaleConsole'
import { useAppStore } from '@/stores'
import { useAuthStore } from '@/stores/auth'
import { useOnboardingTour } from '@/composables/useOnboardingTour'
import { useOnboardingStore } from '@/stores/onboarding'
import AppSidebar from './AppSidebar.vue'
import AppHeader from './AppHeader.vue'

defineProps<{ switchLocked?: boolean }>()
const { enabled } = useWhaleConsole()
const WhaleSection = defineAsyncComponent(() => import('@/features/whale-console/WhaleSection.vue'))
const sidebar = ref<InstanceType<typeof AppSidebar> | null>(null)
const appStore = useAppStore()
useEventListener('keydown', event => {
  if (enabled.value && appStore.mobileOpen && event.key === 'Escape') {
    appStore.setMobileOpen(false)
  }
})
watch(() => appStore.mobileOpen, async open => {
  if (!enabled.value) return
  await nextTick()
  const selector = open ? '.wh-console .wh-close-menu' : '.wh-console .wh-brand-row button'
  document.querySelector<HTMLButtonElement>(selector)?.focus({ preventScroll: true })
})
watch(enabled, () => appStore.setMobileOpen(false))
const authStore = useAuthStore()
const sidebarCollapsed = computed(() => appStore.sidebarCollapsed)
const isAdmin = computed(() => authStore.user?.role === 'admin')

const { replayTour } = useOnboardingTour({
  storageKey: isAdmin.value ? 'admin_guide' : 'user_guide',
  autoStart: true
})

const onboardingStore = useOnboardingStore()

onMounted(() => {
  onboardingStore.setReplayCallback(replayTour)
})

defineExpose({ replayTour })
</script>

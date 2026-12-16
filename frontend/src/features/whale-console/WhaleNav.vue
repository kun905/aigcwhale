<template>
  <div class="wh-brand-row">
    <button type="button" class="wh-icon" :aria-label="t('whale.allFeatures')" :aria-expanded="app.mobileOpen" @click="app.toggleMobileSidebar">
      <Icon name="menu" size="md" />
    </button>
    <RouterLink :to="auth.isAdmin ? '/admin/dashboard' : '/dashboard'" class="wh-logo" :aria-label="app.siteName">
      <img :src="logo" alt="" />
      <span>{{ app.siteName }}</span>
    </RouterLink>
  </div>
  <nav class="wh-nav" :aria-label="t('whale.quickPick')">
    <RouterLink v-for="item in entries" :key="item.to" :to="item.to" :class="{ current: item.active }">
      {{ item.label }}
    </RouterLink>
  </nav>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { useAppStore, useAuthStore } from '@/stores'
import Icon from '@/components/icons/Icon.vue'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import { resolveSiteBillingMode } from '@/utils/siteBillingMode'
import { sanitizeUrl } from '@/utils/url'
import './theme.css'

const app = useAppStore()
const auth = useAuthStore()
const route = useRoute()
const { t } = useI18n()
const logo = computed(() => sanitizeUrl(app.siteLogo || '', { allowRelative: true, allowDataUrl: true }) || '/logo.svg')
const entries = computed(() => {
  const path = route.path
  const items = [{ to: '/keys', label: t('whale.keys'), active: path === '/keys' }]
  if (!auth.isAdmin) {
    items.unshift({ to: '/dashboard', label: t('dashboard.title'), active: path === '/dashboard' })
  }
  if (!auth.isSimpleMode) {
    if (isFeatureFlagEnabled(FeatureFlags.payment)) {
      const kind = resolveSiteBillingMode(app.cachedPublicSettings)
      const label = kind === 'subscription_only' ? t('nav.subscribe')
        : kind === 'recharge_only' ? t('nav.recharge') : t('nav.buySubscription')
      items.push({ to: '/purchase', label, active: path === '/purchase' || path === '/orders' })
    }
    items.push({ to: '/usage', label: t('whale.usageShort'), active: path === '/usage' })
  }
  if (auth.isAdmin) items.push({ to: '/admin/dashboard', label: t('whale.admin'), active: path.startsWith('/admin/') })
  return items
})
</script>

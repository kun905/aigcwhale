<template>
  <div class="wh-heading">
    <h1>{{ pageTitle }}</h1>
    <RouterLink v-if="route.path === '/purchase'" class="wh-text-link" to="/orders">
      {{ t('nav.myOrders') }} <Icon name="chevronRight" size="sm" />
    </RouterLink>
    <span v-if="route.path === '/admin/dashboard'" class="wh-role">
      <Icon name="shield" size="sm" /> {{ t('whale.adminRole') }}
    </span>
  </div>
  <nav v-if="inAdminArea" class="wh-subnav" :aria-label="t('whale.admin')">
    <RouterLink v-for="item in sections" :key="item.to" :to="item.to" :class="{current: item.match}">
      {{ item.name }}
    </RouterLink>
  </nav>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useAuthStore, useAppStore } from '@/stores'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { resolveSiteBillingMode } from '@/utils/siteBillingMode'
import { resolveRouteMetaKeys } from '@/router/title'
import { isFeatureFlagEnabled, FeatureFlags } from '@/utils/featureFlags'
import Icon from '@/components/icons/Icon.vue'

const route = useRoute()
const { t } = useI18n()
const auth = useAuthStore()
const app = useAppStore()
const settings = useAdminSettingsStore()
const pageTitle = computed(() => {
  if (route.path === '/admin/dashboard') return t('whale.admin')
  if (route.path === '/usage') return t('whale.usage')
  if (route.name === 'CustomPage') {
    const custom = [...(app.cachedPublicSettings?.custom_menu_items ?? []), ...settings.customMenuItems]
    return custom.find(item => item.id === route.params.id)?.label || app.siteName
  }
  const meta = resolveRouteMetaKeys(route, { billingMode: resolveSiteBillingMode(app.cachedPublicSettings) })
  return meta.titleKey ? t(meta.titleKey) : (route.meta.title || app.siteName)
})
const inAdminArea = computed(() => route.path.startsWith('/admin/'))
const sections = computed(() => {
  const list = [{ name: t('whale.overview'), to: '/admin/dashboard', match: route.path === '/admin/dashboard' }]
  if (!auth.isSimpleMode) {
    list.push(
      { name: t('whale.users'), to: '/admin/users', match: route.path === '/admin/users' },
      { name: t('whale.channels'), to: '/admin/channels/pricing', match: route.path.startsWith('/admin/channels/') }
    )
    if (settings.paymentEnabled && isFeatureFlagEnabled(FeatureFlags.payment)) {
      list.push({ name: t('whale.orders'), to: '/admin/orders', match: route.path.startsWith('/admin/orders') })
    }
  }
  list.push({ name: t('nav.accounts'), to: '/admin/accounts', match: route.path === '/admin/accounts' })
  return list
})
</script>

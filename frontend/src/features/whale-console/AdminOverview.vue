<template>
  <section class="wh-stack" data-testid="whale-admin">
    <div class="wh-between wh-wrap">
      <div class="wh-inline wh-wrap">
        <slot />
      </div>
      <span v-if="stats.stats_stale" class="wh-warning wh-pill">{{ t('whale.stale') }}</span>
      <span v-else-if="stats.stats_updated_at" class="wh-note">{{ t('whale.updated', { time: formatDateTimeToMinute(stats.stats_updated_at) }) }}</span>
    </div>
    <div class="wh-ops wh-border">
      <div class="wh-stack">
        <div class="wh-between wh-wrap">
          <h2 class="wh-title">{{ t('whale.periodTotal') }}</h2>
          <span class="wh-note">{{ t('whale.avgResponse') }} · {{ duration(stats.average_duration_ms) }}</span>
        </div>
        <WhaleTrend :points="trend" :busy="loading" start-with="requests" />
      </div>
      <div class="wh-stack wh-alerts">
        <h2 class="wh-title">{{ t('whale.attention') }}</h2>
        <RouterLink v-for="row in alerts" :key="row.key" to="/admin/accounts" class="wh-alert">
          <span class="wh-sign" :class="{ 'wh-warning': row.amount > 0 }"><Icon :name="row.icon" size="md" /></span>
          <span>{{ t(row.key) }}</span>
          <b>{{ count(row.amount) }}</b>
          <Icon name="chevronRight" size="sm" />
        </RouterLink>
        <div class="wh-between wh-wrap wh-border">
          <span class="wh-secondary">{{ t('whale.upstream') }}</span>
          <span class="wh-secondary">{{ count(stats.normal_accounts) }} / {{ count(stats.total_accounts) }}</span>
        </div>
      </div>
    </div>
    <div class="wh-today">
      <div v-for="stat in primary" :key="stat.name">
        <span class="wh-secondary">{{ stat.name }}</span>
        <strong class="wh-big">{{ stat.display }}</strong>
      </div>
    </div>
    <div class="wh-monitor-row">
      <section v-if="showMonitor" class="wh-stack">
        <div class="wh-between">
          <h2 class="wh-title">{{ t('whale.monitor') }}</h2>
          <RouterLink to="/admin/channels/monitor" class="wh-text-link">{{ t('nav.channelManagement') }} <Icon name="arrowRight" size="sm"/></RouterLink>
        </div>
        <RouterLink v-if="!useLegacyMonitor" to="/monitor" class="wh-btn">{{ t('nav.channelStatus') }} <Icon name="arrowRight" size="sm"/></RouterLink>
        <div v-else-if="error" class="wh-empty">{{ t('whale.unavailable') }}
          <button type="button" class="wh-btn" @click="reload++">{{ t('whale.retry') }}</button>
        </div>
        <div v-else-if="monitorLoading" class="wh-empty" role="status">{{ t('common.loading') }}</div>
        <div v-else-if="!monitors.length" class="wh-empty">{{ t('whale.noMonitors') }}</div>
        <div v-else class="wh-scroll">
          <table class="wh-table">
            <thead><tr>
              <th>{{ t('whale.channels') }}</th><th class="wh-end">{{ t('whale.availability') }}</th>
              <th class="wh-end">{{ t('whale.latency') }}</th><th class="wh-end">{{ t('common.status') }}</th>
            </tr></thead>
            <tbody>
              <tr v-for="monitor in monitors" :key="monitor.id">
                <td><RouterLink to="/monitor" class="wh-text-link">{{ monitor.name }}</RouterLink></td>
                <td class="wh-end">{{ monitor.last_checked_at && monitor.availability_7d != null ? monitor.availability_7d.toFixed(1)+'%' : '—' }}</td>
                <td class="wh-end">{{ duration(monitor.primary_latency_ms) }}</td>
                <td class="wh-end"><span class="wh-pill" :class="statusStyle(monitor.primary_status)">{{ t(statusText[monitor.primary_status] || 'whale.waiting') }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
      <section class="wh-stack">
        <div class="wh-between">
          <h2 class="wh-title">{{ t('whale.breakdown') }}</h2>
          <RouterLink class="wh-text-link" to="/admin/usage">{{ t('whale.fullUsage') }} <Icon name="arrowRight" size="sm" /></RouterLink>
        </div>
        <CostBreakdown :entries="sources" :loading="loading" />
      </section>
    </div>
    <div class="wh-inline wh-wrap wh-border">
      <RouterLink to="/admin/groups" class="wh-btn"><Icon name="grid" size="sm"/>{{ t('admin.dashboard.groupPricing') }}</RouterLink>
      <RouterLink v-if="batch" to="/batch-image" class="wh-btn"><Icon name="sparkles" size="sm"/>{{ t('admin.dashboard.batchImage') }}</RouterLink>
      <RouterLink v-if="!auth.isSimpleMode && settings.paymentEnabled" to="/admin/orders/dashboard" class="wh-btn">
        <Icon name="creditCard" size="sm" />{{ t('nav.paymentDashboard') }}
      </RouterLink>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DashboardStats, TrendDataPoint, ModelStat } from '@/types'
import type { ChannelMonitor } from '@/api/admin/channelMonitor'
import { channelMonitorAPI } from '@/api/admin/channelMonitor'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { useAuthStore } from '@/stores/auth'
import { isChannelMonitorRouteEnabled, isChannelMonitorV1Mode } from '@/utils/featureFlags'
import { formatDateTimeToMinute } from '@/utils/format'
import Icon from '@/components/icons/Icon.vue'
import { duration, count, usd, compact } from './format'
import WhaleTrend from './WhaleTrend.vue'
import CostBreakdown from './CostBreakdown.vue'

const props = defineProps<{
  stats: DashboardStats
  trend: TrendDataPoint[]
  models: ModelStat[]
  loading: boolean
  batch: boolean
  revision: number
}>()
const { t } = useI18n()
const auth = useAuthStore()
const settings = useAdminSettingsStore()
const showMonitor = computed(() => !auth.isSimpleMode && isChannelMonitorRouteEnabled())
const useLegacyMonitor = computed(() => showMonitor.value && isChannelMonitorV1Mode())
const primary = computed(() => [
  { name: t('admin.dashboard.todayRequests'), display: count(props.stats.today_requests) },
  { name: t('admin.dashboard.activeUsers'), display: count(props.stats.active_users) },
  { name: t('admin.dashboard.todayTokens'), display: compact(props.stats.today_tokens) },
  { name: t('admin.dashboard.actualSpending'), display: usd(props.stats.today_actual_cost) }
])
const alerts = computed(() => [
  { icon: 'exclamationTriangle', key: 'whale.abnormal', amount: props.stats.error_accounts },
  { icon: 'clock', key: 'whale.limited', amount: props.stats.ratelimit_accounts },
  { icon: 'bolt', key: 'whale.overloaded', amount: props.stats.overload_accounts }
] as const)
const sources = computed(() => props.models.map(item => ({
  name: item.model || t('whale.unknown'), amount: item.actual_cost, id: item.model
})))

type Snapshot = Pick<ChannelMonitor, 'id' | 'name' | 'primary_status' | 'last_checked_at' | 'availability_7d' | 'primary_latency_ms'>
const monitors = ref<Snapshot[]>([])
const monitorLoading = ref(false)
const error = ref(false)
const reload = ref(0)
const statusText = {
  operational: 'whale.normal', degraded: 'whale.delayed', failed: 'whale.failed', error: 'whale.failed', '': 'whale.waiting'
}
function statusStyle(status: Snapshot['primary_status']) {
  if (!status) return 'wh-secondary'
  return status === 'operational' ? 'wh-good' : 'wh-warning'
}
watch([useLegacyMonitor, reload, () => props.revision], async ([enabled], _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  monitors.value = []
  error.value = false
  if (!enabled) return
  monitorLoading.value = true
  try {
    const response = await channelMonitorAPI.list({ page: 1, page_size: 5, enabled: true }, { signal: controller.signal })
    if (!controller.signal.aborted) {
      monitors.value = response.items.filter(row => row.enabled).map(row => ({
        id: row.id, name: row.name, primary_status: row.primary_status,
        last_checked_at: row.last_checked_at, availability_7d: row.availability_7d, primary_latency_ms: row.primary_latency_ms
      }))
    }
  } catch {
    if (!controller.signal.aborted) error.value = true
  } finally {
    if (!controller.signal.aborted) monitorLoading.value = false
  }
}, { immediate: true })
</script>

<style scoped>
.wh-ops,.wh-monitor-row{display:grid;grid-template-columns:minmax(0,1.65fr) minmax(280px,1fr);gap:clamp(23px,3vw,42px);padding-top:23px}
.wh-monitor-row{padding:6px 0 10px}
.wh-alerts{border-left:1px solid var(--wh-line);padding-left:clamp(20px,3vw,40px);gap:8px}
.wh-alerts .wh-title{margin:3px 0 11px}
.wh-alert{display:grid;grid-template-columns:auto minmax(0,1fr) auto auto;gap:12px;align-items:center;padding:10px 8px;font-size:14px;border-radius:9px}
.wh-alert:hover{background:var(--wh-surface)}
.wh-sign{width:32px;height:32px;display:grid;place-items:center;border-radius:9px}
.wh-sign:not(.wh-warning){background:var(--wh-soft);color:var(--wh-sub)}
.wh-today{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:14px;border-block:1px solid var(--wh-line);padding:22px 0;margin-block:7px}
.wh-today>div{display:flex;flex-direction:column;gap:5px}
.wh-today>div+div{border-left:1px solid var(--wh-line);padding-left:clamp(20px,3vw,45px)}
.wh-monitor-row>.wh-stack:only-child{grid-column:1/-1}
@media(max-width:850px){
 .wh-ops,.wh-monitor-row{grid-template-columns:1fr}
 .wh-alerts{padding:15px 0 0;border-left:0;border-top:1px solid var(--wh-line);display:grid;grid-template-columns:repeat(3,minmax(0,1fr))}
 .wh-alerts .wh-title,.wh-alerts .wh-border{grid-column:1/-1}
 .wh-alert{padding:8px;gap:7px;background:var(--wh-surface);grid-template-columns:auto 1fr auto}
 .wh-alert>svg{display:none}
 .wh-monitor-row .wh-stack{gap:11px}
}
@media(max-width:600px){
 .wh-today{grid-template-columns:repeat(2,minmax(0,1fr));gap:20px 12px}
 .wh-today>div+div{padding-left:0;border-left:0}
 .wh-alerts{display:flex;padding-top:10px;gap:5px}
 .wh-alerts .wh-title{margin:4px 0 8px}
 .wh-alert{grid-template-columns:auto 1fr auto auto}
 .wh-alert>svg{display:block}
 .wh-sign{width:27px;height:27px}
 .wh-alerts .wh-border{margin-top:8px}
 .wh-monitor-row{gap:21px}
}
</style>

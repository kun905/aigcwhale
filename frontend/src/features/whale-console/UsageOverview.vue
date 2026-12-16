<template>
  <div class="wh-stack" data-testid="whale-usage">
    <div class="wh-between wh-wrap">
      <div class="wh-inline wh-wrap wh-filters"><slot /></div>
      <div v-if="stats && !loading" class="wh-secondary wh-inline wh-wrap">
        <span>{{ t('whale.standardCost') }} · {{ usd(stats.total_cost) }}</span>
        <span>{{ t('whale.avgResponse') }} · {{ duration(stats.average_duration_ms) }}</span>
      </div>
    </div>
    <div class="wh-cost-space wh-border">
      <WhaleTrend v-if="stats || loading" :summary="summary" :points="trend" :busy="loading" />
      <div v-else class="wh-empty" role="status">{{ t('usage.statsUnavailable') }}</div>
      <div class="wh-sources wh-stack">
        <div class="wh-between wh-wrap">
          <h3 class="wh-title">{{ t('whale.breakdown') }}</h3>
          <div class="wh-tabs">
            <button v-for="tab in tabs" :key="tab" type="button" class="wh-tab" :aria-pressed="active === tab" @click="active=tab">
              {{ t('whale.' + tab) }}
            </button>
          </div>
        </div>
        <CostBreakdown :entries="entries" :loading="loading || (active === 'models' && modelsLoading)" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { UsageStatsResponse, ModelStat, GroupStat, TrendDataPoint } from '@/types'
import { usd, duration } from './format'
import WhaleTrend from './WhaleTrend.vue'
import CostBreakdown from './CostBreakdown.vue'

const props = defineProps<{
  stats: UsageStatsResponse | null
  models: ModelStat[]
  groups: GroupStat[]
  trend: TrendDataPoint[]
  loading: boolean
  modelsLoading: boolean
}>()
const { t } = useI18n()
const tabs = ['models', 'groups', 'endpoints'] as const
const active = ref<typeof tabs[number]>('models')
const summary = computed(() => props.stats ? {
  actual_cost: props.stats.total_actual_cost,
  requests: props.stats.total_requests,
  total_tokens: props.stats.total_tokens
} : undefined)
const entries = computed(() => {
  if (active.value === 'models') {
    return props.models.map(x => ({ id: x.model, name: x.model || t('whale.unknown'), amount: x.actual_cost }))
  }
  if (active.value === 'groups') {
    return props.groups.map(x => ({ id: x.group_id, name: x.group_name || t('whale.noGroup'), amount: x.actual_cost }))
  }
  return (props.stats?.endpoints || []).map(x => ({ id: x.endpoint, name: x.endpoint || t('whale.unknown'), amount: x.actual_cost }))
})
</script>

<style scoped>
.wh-filters{flex:1 1 570px}
.wh-filters :deep(.wh-key-select){flex-shrink:1;min-width:0}
@media(max-width:640px){.wh-filters :deep(.wh-key-select){flex:1 1 100%}}
.wh-cost-space{display:grid;grid-template-columns:minmax(0,1.55fr) minmax(340px,1fr);gap:clamp(22px,3vw,42px);padding-top:23px}
.wh-sources{border-left:1px solid var(--wh-line);padding-left:clamp(22px,3vw,42px);gap:21px}
@media(max-width:930px){.wh-cost-space{grid-template-columns:minmax(0,1fr)}.wh-sources{border-left:0;border-top:1px solid var(--wh-line);padding:18px 0 0}}
</style>

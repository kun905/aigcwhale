<template>
  <div class="wh-stack" data-testid="whale-keys">
    <div class="wh-between wh-wrap">
      <div class="wh-inline wh-wrap wh-key-filter">
        <SearchInput :model-value="search" :placeholder="t('keys.searchPlaceholder')" @update:model-value="emit('update:search', $event)" @search="emit('search')" />
        <Select :model-value="group" :options="groupOptions" @update:model-value="emit('group', $event)" />
        <Select :model-value="status" :options="statusOptions" @update:model-value="emit('status', $event)" />
      </div>
      <div class="wh-inline">
        <button type="button" class="wh-icon" :aria-label="t('common.refresh')" :disabled="loading" @click="refresh">
          <Icon name="refresh" size="md" :class="{ 'animate-spin': loading }" />
        </button>
        <button type="button" class="wh-btn wh-primary" @click="emit('create')">
          <Icon name="plus" size="sm" /> {{ t('keys.createKey') }}
        </button>
      </div>
    </div>
    <EndpointPopover
      v-if="settings?.api_base_url || settings?.custom_endpoints?.length"
      :api-base-url="settings.api_base_url"
      :custom-endpoints="settings.custom_endpoints || []"
    />
    <div v-if="loading" class="wh-empty" role="status">{{ t('common.loading') }}</div>
    <div v-else-if="!current" class="wh-empty">
      {{ t('whale.emptyKeys') }}
      <button v-if="search || status || group !== ''" type="button" class="wh-btn" @click="emit('clear')">{{ t('whale.reset') }}</button>
    </div>
    <div v-else class="wh-keys-grid">
      <nav class="wh-key-list" :aria-label="t('whale.keySelect')">
        <button
          v-for="item in items"
          :key="item.id"
          type="button"
          :aria-pressed="current.id === item.id"
          :title="item.name"
          @click="chosen = item.id"
        >
          <span class="wh-key-mark"><Icon name="key" size="md" /></span>
          <span class="min-w-0 flex-1">
            <b class="block truncate">{{ item.name }}</b>
            <span class="wh-note wh-mono">{{ masked(item) }}</span>
          </span>
          <i :class="{ live: item.status === 'active' }" :aria-label="t('keys.status.' + item.status)"></i>
        </button>
      </nav>
      <select v-model="chosen" class="wh-input wh-key-mobile" :aria-label="t('whale.keySelect')">
        <option v-for="item in items" :key="item.id" :value="item.id">{{ item.name }} · {{ masked(item) }}</option>
      </select>
      <section class="wh-stack wh-key-body">
        <div class="wh-between wh-wrap">
          <div class="min-w-0">
            <div class="wh-inline wh-wrap">
              <h2 class="min-w-0 break-all text-xl font-semibold">{{ current.name }}</h2>
              <span class="wh-pill" :class="current.status === 'active' ? 'wh-good' : 'wh-muted'">{{ t('keys.status.' + current.status) }}</span>
            </div>
            <div class="wh-inline wh-wrap wh-key-info">
              <span>{{ current.group?.name || t('whale.noGroup') }}</span>
              <button type="button" :aria-label="t('whale.copy')" :title="t('whale.copy')" @click="emit('copy', current)">
                <span class="wh-mono">{{ masked(current) }}</span>
                <Icon :name="copiedId === current.id ? 'check' : 'copy'" size="sm" />
              </button>
              <span>{{ current.last_used_at ? formatDateTimeToMinute(current.last_used_at) : t('whale.never') }}</span>
            </div>
          </div>
          <div class="wh-inline">
            <button type="button" class="wh-btn" @click="emit('use', current)">
              <Icon name="terminal" size="sm" />{{ t('keys.useKey') }}
            </button>
            <button type="button" class="wh-btn" @click="emit('edit', current)">
              <Icon name="edit" size="sm" />{{ t('common.edit') }}
            </button>
          </div>
        </div>
        <div class="wh-border">
          <div v-if="error" class="wh-empty" role="status">
            {{ t('whale.unavailable') }}
            <button class="wh-btn" type="button" @click="reload++">{{ t('whale.retry') }}</button>
          </div>
          <WhaleTrend v-else :points="points" :busy="busy" hide-tokens>
            <div class="wh-tabs">
              <button v-for="n in [7,30]" :key="n" type="button" class="wh-tab" :aria-pressed="days === n" @click="days = n">
                {{ t('whale.days', { n }) }}
              </button>
            </div>
          </WhaleTrend>
        </div>
        <div class="wh-inline wh-quota">
          <span class="wh-secondary">{{ t('whale.quota') }}</span>
          <div v-if="current.quota" class="wh-quota-meter"><span :style="{ width: percent + '%' }"></span></div>
          <span v-else class="flex-1"></span>
          <span>{{ usd(current.quota_used) }} <span class="wh-secondary">/ {{ current.quota ? usd(current.quota) : t('whale.noLimit') }}</span></span>
          <button type="button" class="wh-icon" :aria-label="t('whale.changeLimit')" @click="emit('edit', current)"><Icon name="cog" size="md" /></button>
        </div>
        <div class="wh-between wh-border">
          <h3 class="wh-title">{{ t('whale.daily') }}</h3>
          <RouterLink
            v-if="!simple"
            class="wh-text-link"
            :to="{ path: '/usage', query: { api_key_id: current.id, days } }"
          >{{ t('whale.fullUsage') }} <Icon name="arrowRight" size="sm" /></RouterLink>
        </div>
        <div v-if="points.length" class="wh-scroll">
          <table class="wh-table">
            <thead><tr><th>{{ t('whale.date') }}</th><th class="wh-end">{{ t('whale.requests') }}</th><th class="wh-end">Tokens</th><th class="wh-end">{{ t('whale.spend') }}</th></tr></thead>
            <tbody><tr v-for="point in recent" :key="point.date">
              <td>{{ point.date }}</td><td class="wh-end">{{ count(point.requests) }}</td><td class="wh-end">{{ compact(point.total_tokens) }}</td><td class="wh-end">{{ usd(point.actual_cost) }}</td>
            </tr></tbody>
          </table>
        </div>
        <div v-if="days > 7 && points.length > 7" class="wh-between">
          <button type="button" class="wh-text-link" @click="expanded = !expanded">{{ t(expanded ? 'common.collapse' : 'whale.viewMore') }}</button>
        </div>
      </section>
    </div>
    <Pagination v-if="pagination.total > 0" :page="pagination.page" :total="pagination.total" :page-size="pagination.page_size"
      @update:page="emit('page', $event)" @update:page-size="emit('size', $event)" />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ApiKey, PublicSettings } from '@/types'
import { usageAPI } from '@/api'
import { formatDateTimeToMinute } from '@/utils/format'
import Icon from '@/components/icons/Icon.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Pagination from '@/components/common/Pagination.vue'
import EndpointPopover from '@/components/keys/EndpointPopover.vue'
import WhaleTrend from './WhaleTrend.vue'
import { count, compact, usd, type UsagePoint } from './format'

const props = defineProps<{
  items: ApiKey[]
  pagination: { page: number; page_size: number; total: number }
  loading: boolean
  settings: PublicSettings | null
  status: string
  search: string
  group: string | number
  groupOptions: { value: string | number; label: string }[]
  statusOptions: { value: string; label: string }[]
  copiedId: number | null
  simple: boolean
}>()
const emit = defineEmits<{
  'update:search': [text: string]
  search: []
  group: [value: string | number | boolean | null]
  status: [value: string | number | boolean | null]
  create: []
  reload: []
  clear: []
  copy: [item: ApiKey]
  use: [item: ApiKey]
  edit: [item: ApiKey]
  page: [page: number]
  size: [size: number]
}>()
const { t } = useI18n()
const chosen = defineModel<number | null>('selected', { default: null })
const days = defineModel<number>('days', { default: 7 })
const points = ref<UsagePoint[]>([])
const busy = ref(false)
const error = ref(false)
const expanded = ref(false)
const reload = ref(0)
const current = computed(() => props.items.find(k => k.id === chosen.value) || props.items[0])
const percent = computed(() => {
  const k = current.value
  return k?.quota > 0 ? Math.max(0, Math.min(100, k.quota_used / k.quota * 100)) : 0
})
const recent = computed(() => points.value.slice(expanded.value ? 0 : -7).reverse())
const masked = (key: ApiKey) => '•••• ' + (key.key?.length > 4 ? key.key.slice(-4) : String(key.id))

function refresh() {
  emit('reload')
}

watch([() => props.loading, () => current.value?.id, days, reload], async ([loading, id, range], _, onCleanup) => {
  let discarded = false
  onCleanup(() => { discarded = true })
  points.value = []
  expanded.value = false
  error.value = false
  if (loading || !id) {
    busy.value = false
    return
  }
  chosen.value = id
  busy.value = true
  try {
    const result = await usageAPI.getMyApiKeyDailyUsage(id, range)
    if (!discarded) points.value = [...(result.items || [])].sort((a, b) => a.date.localeCompare(b.date))
  } catch {
    if (!discarded) error.value = true
  } finally {
    if (!discarded) busy.value = false
  }
}, { immediate: true })
</script>

<style scoped>
.wh-keys-grid{display:grid;grid-template-columns:clamp(210px,23vw,300px) minmax(0,1fr);gap:clamp(25px,3.8vw,54px);min-width:0}
.wh-key-filter{flex:1}
.wh-key-filter>:first-child{width:min(100%,250px)}
.wh-key-filter>:not(:first-child){width:154px}
.wh-key-list{display:flex;flex-direction:column;gap:5px;border-right:1px solid var(--wh-line);padding:0 20px 1px 0;max-height:calc(100dvh - 260px);min-height:325px;overflow-y:auto}
.wh-key-list button{display:flex;align-items:center;gap:11px;min-width:0;text-align:left;padding:11px;border-radius:11px;font-size:14px;line-height:1.5}
.wh-key-list button[aria-pressed=true],.wh-key-list button:hover{background:var(--wh-soft)}
.wh-key-list button b{font-weight:580}
.wh-key-list button i{width:7px;height:7px;flex:none;border-radius:50%;background:var(--wh-edge)}
.wh-key-list button .live{background:var(--wh-brand)}
.wh-key-mark{display:grid;place-items:center;background:var(--wh-surface);border:1px solid var(--wh-line);border-radius:10px;width:36px;height:36px;flex:none}
.wh-key-list button[aria-pressed=true] .wh-key-mark{background:var(--wh-solid);color:var(--wh-inverse);border-color:var(--wh-solid)}
.wh-key-info{margin-top:8px;gap:9px 16px;overflow-wrap:anywhere;color:var(--wh-sub);font-size:13px}
.wh-key-info button{display:inline-flex;align-items:center;gap:6px}
.wh-key-body{gap:17px}
.wh-muted{background:var(--wh-soft);color:var(--wh-sub)}
.wh-quota{min-width:0;font-size:13.5px;flex-wrap:wrap}
.wh-quota-meter{height:5px;flex:1;min-width:40px;border-radius:7px;background:var(--wh-soft);overflow:hidden}
.wh-quota-meter span{display:block;height:100%;background:var(--wh-brand);border-radius:7px}
.wh-keys-grid .wh-input.wh-key-mobile{display:none}
@media(max-width:880px){
 .wh-keys-grid{gap:20px;grid-template-columns:193px minmax(0,1fr)}
 .wh-key-list{padding-right:12px}
 .wh-key-list button{padding:10px 8px;gap:8px}
 .wh-key-filter>:not(:first-child){width:132px}
}
@media(max-width:700px){
 .wh-keys-grid{display:flex;flex-direction:column;gap:17px}
 .wh-key-list{display:none}
 .wh-keys-grid .wh-input.wh-key-mobile{display:block;width:100%}
 .wh-key-filter{display:grid;width:100%;grid-template-columns:1fr 1fr;gap:9px;flex:auto}
 .wh-key-filter>:first-child{grid-column:span 2;width:100%}
 .wh-key-filter>:not(:first-child){width:100%}
 .wh-key-info{font-size:12px;gap:8px}
 .wh-quota{gap:6px}
 .wh-quota .wh-secondary{font-size:12px}
}
</style>

<template>
  <div class="wh-costs">
    <div v-if="loading" class="wh-empty">{{ t('common.loading') }}</div>
    <div v-else-if="!items.length" class="wh-empty">{{ t('whale.noCharge') }}</div>
    <div v-for="(item, i) in items" v-else :key="item.id" class="wh-cost-item">
      <div class="wh-between">
        <span>{{ item.name }}</span>
        <b>{{ usd(item.amount) }}</b>
      </div>
      <div class="wh-line" aria-hidden="true">
        <span :style="{width: (total ? item.amount / total * 100 : 0) + '%', opacity: Math.max(0.46,1-i*.15)}"></span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { usd } from './format'
const props = defineProps<{
  entries: { id: string | number; name: string; amount: number }[]
  loading?: boolean
}>()
const { t } = useI18n()
const items = computed(() => [...props.entries].sort((a,b) => b.amount - a.amount).slice(0,5))
const total = computed(() => props.entries.reduce((sum,item) => sum + item.amount, 0))
</script>

<style scoped>
.wh-costs{display:flex;flex-direction:column;gap:17px;min-width:0}
.wh-cost-item{display:flex;flex-direction:column;gap:8px;font-size:13px}
.wh-cost-item b{font-weight:570;white-space:nowrap}
.wh-cost-item .wh-between span{overflow-wrap:anywhere}
.wh-line{background:var(--wh-soft);height:6px;border-radius:6px;overflow:hidden}
.wh-line span{display:block;height:100%;background:var(--wh-brand);border-radius:6px}
.wh-cost-item:first-child .wh-line span{background:var(--wh-ink)}
</style>

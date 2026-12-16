<template>
  <section class="wh-graph" :aria-busy="busy">
    <div class="wh-graph-head">
      <div class="wh-metrics" role="group" :aria-label="t('whale.metric')">
        <button
          v-for="item in metrics"
          :key="item.field"
          type="button"
          :aria-pressed="metric === item.field"
          @click="metric = item.field"
        >
          <span>{{ item.field === 'total_tokens' ? 'Tokens' : t(item.label) }}</span>
          <b>{{ busy || !hasTotals ? '—' : item.format(totals[item.field]) }}</b>
        </button>
      </div>
      <slot />
    </div>
    <div class="wh-plot">
      <div v-if="busy" class="wh-empty" role="status">{{ t('common.loading') }}</div>
      <div v-else-if="!points.length" class="wh-empty" role="status">{{ t('whale.noActivity') }}</div>
      <Line v-else :data="data" :options="options" :aria-label="title" />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useMutationObserver } from '@vueuse/core'
import { Chart as ChartJS, CategoryScale, LinearScale, LineElement, PointElement, Tooltip, Filler } from 'chart.js'
import type { ChartOptions } from 'chart.js'
import { Line } from 'vue-chartjs'
import { compact, count, usd, type UsagePoint } from './format'

ChartJS.register(CategoryScale, LinearScale, LineElement, PointElement, Tooltip, Filler)
type Metric = 'actual_cost' | 'requests' | 'total_tokens'
const props = defineProps<{
  points: UsagePoint[]
  busy?: boolean
  summary?: Record<Metric, number>
  startWith?: Metric
  hideTokens?: boolean
}>()
const { t } = useI18n()
const dark = ref(document.documentElement.classList.contains('dark'))
useMutationObserver(document.documentElement, () => {
  dark.value = document.documentElement.classList.contains('dark')
}, { attributes: true, attributeFilter: ['class'] })
const metric = ref<Metric>(props.startWith || 'actual_cost')
const labels = {
  requests: 'whale.requestTrend',
  total_tokens: 'whale.tokensTrend',
  actual_cost: 'whale.costTrend'
}
const title = computed(() => t(labels[metric.value]))
const metrics = computed(() => {
  const all = [
    { field: 'actual_cost', label: 'whale.spend', format: usd },
    { field: 'requests', label: 'whale.requests', format: count },
    { field: 'total_tokens', label: 'Tokens', format: compact }
  ] as const
  return all.filter(item => !props.hideTokens || item.field !== 'total_tokens')
})
const hasTotals = computed(() => !!props.summary || props.points.length > 0)
const totals = computed(() => {
  if (props.summary) return props.summary
  return props.points.reduce((sum, point) => {
    sum.actual_cost += point.actual_cost || 0
    sum.requests += point.requests || 0
    sum.total_tokens += point.total_tokens || 0
    return sum
  }, { actual_cost: 0, requests: 0, total_tokens: 0 })
})
const color = computed(() => dark.value ? '#84d3bc' : '#1b7b68')
const data = computed(() => ({
  labels: props.points.map(x => x.date),
  datasets: [{
    label: title.value,
    data: props.points.map(row => row[metric.value]),
    pointRadius: props.points.length > 12 ? 0 : 2.6,
    pointHitRadius: 12, pointHoverRadius: 4, pointBackgroundColor: color.value,
    borderColor: color.value, borderWidth: 2, backgroundColor: color.value + '10',
    fill: true, cubicInterpolationMode: 'monotone' as const
  }]
}))
const options = computed<ChartOptions<'line'>>(() => {
  const muted = dark.value ? '#b5b8ba' : '#727578'
  return {
    animation: false, responsive: true, maintainAspectRatio: false,
    interaction: { intersect: false, mode: 'index' },
    plugins: {
      legend: { display: false },
      tooltip: { callbacks: { label: ctx => metric.value === 'actual_cost' ? usd(ctx.parsed.y) : count(ctx.parsed.y) } }
    },
    scales: {
      x: {
        grid: { display: false }, border: { display: false },
        ticks: {
          color: muted, maxRotation: 0, maxTicksLimit: 7, font: { size: 11 },
          callback: (_, i) => {
            const date = props.points[i]?.date || ''
            const daily = date.slice(5, 10).replace('-', '/')
            return date.length > 10 ? daily + ' ' + date.slice(11, 16) : daily || date
          }
        }
      },
      y: {
        beginAtZero: true, grace: '10%', border: { display: false, dash: [3, 4] },
        grid: { color: dark.value ? '#37393b' : '#e9ebeb' },
        ticks: {
          color: muted, maxTicksLimit: 4, font: { size: 11 },
          callback: v => metric.value === 'actual_cost' ? '$' + Number(v).toLocaleString(undefined, { maximumFractionDigits: 6 }) : compact(Number(v))
        }
      }
    }
  }
})
</script>

<style scoped>
.wh-graph{min-width:0}
.wh-graph-head{display:flex;align-items:flex-start;justify-content:space-between;gap:14px;flex-wrap:wrap}
.wh-metrics{display:flex;align-items:flex-start;flex-wrap:wrap;gap:16px clamp(16px,3vw,42px);min-width:0}
.wh-metrics button{text-align:left;display:flex;flex-direction:column;gap:6px;color:var(--wh-sub);min-width:0}
.wh-metrics span{font-size:13px}
.wh-metrics b{font-size:clamp(20px,1.75vw,26px);letter-spacing:-.5px;line-height:1.25;font-weight:535;word-break:break-word}
.wh-metrics button[aria-pressed=true]{color:var(--wh-ink)}
.wh-metrics button[aria-pressed=true] b{font-weight:620}
.wh-metrics button[aria-pressed=true] span:before{content:'';display:inline-block;vertical-align:2px;margin-right:6px;width:7px;height:7px;border-radius:50%;background:var(--wh-brand)}
.wh-plot{position:relative;min-width:0;height:clamp(178px,16vw,228px);margin-top:18px}
.wh-plot .wh-empty{height:100%}
@media(max-width:620px){
 .wh-metrics{gap:13px 17px}
 .wh-metrics b{font-size:19px}
 .wh-metrics span{font-size:12px}
 .wh-plot{height:165px}
}
</style>

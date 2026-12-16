<template>
  <div class="wh-records">
    <div v-if="loading" class="wh-empty" role="status">{{ t('common.loading') }}</div>
    <div v-else-if="!selected" class="wh-empty">{{ t('common.noData') }}</div>
    <template v-else>
      <div class="wh-record-picker">
        <div class="wh-between">
          <span class="wh-note">{{ t('whale.pageSlice', { n: items.length }) }}</span>
          <div class="wh-inline">
            <button type="button" class="wh-icon" :aria-label="t('whale.prev')" :disabled="index === 0" @click="select(index - 1)">
              <Icon name="chevronLeft" size="sm" />
            </button>
            <span class="wh-secondary">{{ index+1 }} / {{ items.length }}</span>
            <button type="button" class="wh-icon" :aria-label="t('whale.next')" :disabled="index + 1 >= items.length" @click="select(index + 1)">
              <Icon name="chevronRight" size="sm" />
            </button>
          </div>
        </div>
        <select class="wh-input wh-record-select" :value="index" :aria-label="t('whale.selectItem')" @change="select(Number(($event.target as HTMLSelectElement).value))">
          <option v-for="(record,i) in items" :key="record.id" :value="i">{{ title(record) }} · {{ subtitle(record) }}</option>
        </select>
        <div class="wh-record-list">
          <button v-for="(record,i) in items" :key="record.id" type="button"
            :aria-pressed="record.id === selected.id" :title="title(record)" @click="select(i)">
            <span class="wh-record-icon">
              <Icon :name="isUser(record) ? 'user' : isOrder(record) ? 'creditCard' : 'cloud'" size="md" />
            </span>
            <span class="min-w-0 flex-1">
              <b class="block truncate">{{ title(record) }}</b>
              <span class="wh-note block truncate">{{ subtitle(record) }}</span>
            </span>
            <OrderStatusBadge v-if="isOrder(record)" :status="record.status" />
            <span v-else class="wh-pill" :class="record.status === 'active' ? 'wh-good' : 'wh-secondary'">
              {{ t(record.status === 'active' ? 'whale.active' : 'whale.inactive') }}
            </span>
            <Icon name="chevronRight" size="sm" />
          </button>
        </div>
      </div>
      <article class="wh-record-detail wh-panel wh-stack" aria-live="polite">
        <div class="wh-between wh-wrap">
          <h2 class="wh-title">{{ title(selected) }}</h2>
          <OrderStatusBadge v-if="isOrder(selected)" :status="selected.status" />
          <span v-else class="wh-pill" :class="selected.status === 'active' ? 'wh-good' : 'wh-secondary'">
            {{ t(selected.status === 'active' ? 'whale.active' : 'whale.inactive') }}
          </span>
        </div>
        <template v-if="isUser(selected)">
          <div>
            <p class="wh-secondary">{{ t('whale.available') }}</p>
            <strong class="wh-big">{{ usd(selected.balance) }}</strong>
          </div>
          <dl class="wh-details wh-border">
            <div><dt>{{ t('common.email') }}</dt><dd>{{ selected.email }}</dd></div>
            <div><dt>{{ t('whale.role') }}</dt><dd>{{ t(selected.role === 'admin' ? 'whale.adminRole' : 'whale.regularRole') }}</dd></div>
            <div><dt>{{ t('whale.concurrency') }}</dt><dd>{{ selected.concurrency }}</dd></div>
            <div v-if="selected.frozen_balance"><dt>{{ t('whale.frozen') }}</dt><dd>{{ usd(selected.frozen_balance) }}</dd></div>
            <div><dt>{{ t('whale.created') }}</dt><dd>{{ formatDateTimeToMinute(selected.created_at) }}</dd></div>
          </dl>
          <div class="wh-inline wh-wrap">
            <button type="button" class="wh-btn" @click="emit('editUser', selected)">{{ t('common.edit') }}</button>
            <button type="button" class="wh-btn" @click="emit('viewKeys', selected)">{{ t('whale.viewUserKeys') }}</button>
            <RouterLink :to="{ path:'/admin/usage', query:{user_id:selected.id} }" class="wh-btn wh-primary">{{ t('whale.userStats') }}</RouterLink>
          </div>
        </template>
        <template v-else-if="isOrder(selected)">
          <div>
            <p class="wh-secondary">{{ t('whale.paid') }}</p>
            <strong class="wh-big">{{ formatPaymentAmount(selected.pay_amount, selected.currency, locale) }}</strong>
          </div>
          <dl class="wh-details wh-border">
            <div><dt>{{ t('whale.orderNumber') }}</dt><dd>{{ selected.out_trade_no }}</dd></div>
            <div><dt>{{ t('whale.userKey') }}</dt><dd>#{{ selected.user_id }}</dd></div>
            <div><dt>{{ t('whale.payMethod') }}</dt><dd>{{ selected.payment_type }}</dd></div>
            <div><dt>{{ t('payment.orders.creditedAmount') }}</dt><dd>{{ usd(selected.amount) }}</dd></div>
            <div><dt>{{ t('whale.created') }}</dt><dd>{{ formatDateTimeToMinute(selected.created_at) }}</dd></div>
          </dl>
          <button class="wh-btn wh-primary" type="button" @click="emit('viewOrder', selected)">{{ t('payment.admin.orderDetail') }}</button>
        </template>
        <template v-else>
          <p v-if="selected.description" class="wh-secondary">{{ selected.description }}</p>
          <div><p class="wh-secondary">{{ t('whale.pricing') }}</p><b class="wh-big">{{ selected.model_pricing?.length || 0 }}</b></div>
          <dl class="wh-details wh-border">
            <div><dt>{{ t('whale.linkedGroups') }}</dt><dd>{{ selected.group_ids?.length || 0 }}</dd></div>
            <div><dt>{{ t('whale.onlyListed') }}</dt><dd>{{ t(selected.restrict_models ? 'common.yes' : 'common.no') }}</dd></div>
            <div><dt>{{ t('whale.created') }}</dt><dd>{{ formatDateTimeToMinute(selected.created_at) }}</dd></div>
          </dl>
          <div v-if="modelNames.length" class="wh-inline wh-wrap">
            <span v-for="name in modelNames.slice(0, 6)" :key="name" class="wh-model-chip">{{ name }}</span>
            <span v-if="modelNames.length > 6" class="wh-note">+{{ modelNames.length - 6 }}</span>
          </div>
          <div class="wh-inline wh-wrap">
            <button class="wh-btn wh-primary" type="button" @click="emit('editChannel', selected)">{{ t('common.edit') }}</button>
            <RouterLink v-if="monitorEnabled" class="wh-btn" to="/admin/channels/monitor">{{ t('nav.channelMonitor') }}</RouterLink>
          </div>
        </template>
      </article>
    </template>
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { isChannelMonitorRouteEnabled } from '@/utils/featureFlags'
import Icon from '@/components/icons/Icon.vue'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import { formatPaymentAmount } from '@/components/payment/currency'
import { formatDateTimeToMinute } from '@/utils/format'
import type { AdminUser } from '@/types'
import type { PaymentOrder } from '@/types/payment'
import type { Channel } from '@/api/admin/channels'
import { usd } from './format'

type Entry = AdminUser | PaymentOrder | Channel
const props = defineProps<{ items: Entry[]; loading: boolean }>()
const emit = defineEmits<{
  editUser: [user: AdminUser]
  viewKeys: [user: AdminUser]
  editChannel: [channel: Channel]
  viewOrder: [order: PaymentOrder]
}>()
const { t, locale } = useI18n()
const monitorEnabled = computed(isChannelMonitorRouteEnabled)
const selectedId = ref<number | null>(null)
const index = computed(() => Math.max(0, props.items.findIndex(entry => entry.id === selectedId.value)))
const selected = computed(() => props.items[index.value])

function select(i: number) {
  if (props.items[i]) selectedId.value = props.items[i].id
}
function isUser(item: Entry): item is AdminUser {
  return 'role' in item
}
function isOrder(item: Entry): item is PaymentOrder {
  return 'order_type' in item
}
function title(item: Entry) {
  if (isUser(item)) return item.username || item.email || '#' + item.id
  if (isOrder(item)) return item.out_trade_no || '#' + item.id
  return item.name
}
function subtitle(item: Entry) {
  if (isUser(item)) return item.email + ' · ' + usd(item.balance)
  if (isOrder(item)) return '#' + item.user_id + ' · ' + formatPaymentAmount(item.pay_amount, item.currency, locale.value)
  return t('whale.groupCount', {n: item.group_ids?.length || 0}) + ' · ' + t('whale.pricingCount', {n: item.model_pricing?.length || 0})
}
const modelNames = computed(() => {
  const entry = selected.value
  if (!entry || isUser(entry) || isOrder(entry)) return []
  return [...new Set((entry.model_pricing || []).flatMap(price => price.models || []))]
})
</script>

<style scoped>
.wh-records{display:grid;grid-template-columns:minmax(0,1.3fr) minmax(325px,1fr);gap:clamp(22px,3.5vw,54px);align-items:start;padding:20px;min-width:0}
.wh-records>.wh-empty{grid-column:1/-1}
.wh-record-picker{min-width:0;display:flex;flex-direction:column;gap:10px}
.wh-record-list{min-height:220px;max-height:clamp(355px,58dvh,800px);overflow-y:auto;display:flex;flex-direction:column;gap:5px;padding:2px}
.wh-record-list button{display:flex;align-items:center;gap:14px;padding:13px;text-align:left;border-radius:11px;width:100%;font-size:14px}
.wh-record-list button[aria-pressed=true],.wh-record-list button:hover{background:var(--wh-soft)}
.wh-record-list .wh-record-icon{display:grid;place-items:center;width:35px;height:35px;flex:none;background:var(--wh-surface);color:var(--wh-sub);border-radius:10px}
.wh-record-list button[aria-pressed=true] .wh-record-icon{background:var(--wh-solid);color:var(--wh-inverse)}
.wh-record-list b{font-weight:575;margin-bottom:3px}
.wh-record-select{display:none!important}
.wh-record-detail{overflow-wrap:anywhere;text-align:left;min-width:0}
.wh-record-detail .wh-model-chip{background:var(--wh-soft);border-radius:7px;padding:5px 8px;font-size:12px}
@media(max-width:860px){
 .wh-records{display:flex;flex-direction:column;gap:15px;padding:13px}
 .wh-record-picker,.wh-record-detail{width:100%}
 .wh-record-list{display:none}
 .wh-record-select{display:block!important;width:100%}
}
@media(max-width:600px){.wh-records{padding:0}.wh-record-detail .wh-btn{flex:1}}
</style>

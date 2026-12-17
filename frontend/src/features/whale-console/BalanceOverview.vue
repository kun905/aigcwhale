<template>
  <aside class="wh-funds-overview">
    <section class="wh-balance-card">
      <div class="wh-between">
        <span class="wh-inline">
          <img :src="logo" alt="" />
          {{ app.siteName }}
        </span>
        <span class="wh-mono">USD</span>
      </div>
      <div>
        <div class="text-sm">{{ t('common.availableBalance') }}</div>
        <strong>{{ usd(auth.user?.balance) }}</strong>
        <p v-if="auth.user?.frozen_balance" class="text-xs">{{ t('common.frozenBalance') }} · {{ usd(auth.user.frozen_balance) }}</p>
      </div>
    </section>
    <div class="wh-between wh-acct">
      <span class="wh-secondary">{{ t(subscription ? 'whale.subscriptionAccount' : 'payment.rechargeAccount') }}</span>
      <b>{{ auth.user?.username || auth.user?.email }}</b>
    </div>
    <div class="wh-history">
      <div class="wh-between">
        <h2 class="wh-title">{{ t('whale.recentOrders') }}</h2>
        <RouterLink to="/orders" class="wh-text-link">{{ t('whale.allOrders') }}<Icon name="chevronRight" size="sm" /></RouterLink>
      </div>
      <div v-if="loading" role="status" class="wh-empty">{{ t('common.loading') }}</div>
      <div v-else-if="failed" class="wh-empty" role="status">
        {{ t('whale.unavailable') }}
        <button type="button" class="btn btn-secondary btn-sm" @click="load">{{ t('whale.retry') }}</button>
      </div>
      <div v-else-if="orders.length === 0" class="wh-empty">{{ t('common.noData') }}</div>
      <RouterLink v-for="order in orders" v-else :key="order.id" class="wh-order-item" to="/orders">
        <span class="wh-payment-mark"><Icon name="creditCard" size="md" /></span>
        <div class="min-w-0">
          <b>{{ formatPaymentAmount(order.pay_amount, order.currency, locale) }}</b>
          <p class="wh-note">{{ formatDateTimeToMinute(order.created_at) }}</p>
        </div>
        <OrderStatusBadge :status="order.status" />
      </RouterLink>
    </div>
  </aside>
</template>

<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore, useAppStore } from '@/stores'
import { paymentAPI } from '@/api/payment'
import type { PaymentOrder } from '@/types/payment'
import { sanitizeUrl } from '@/utils/url'
import { formatDateTimeToMinute } from '@/utils/format'
import { formatPaymentAmount } from '@/components/payment/currency'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import Icon from '@/components/icons/Icon.vue'
defineProps<{ subscription: boolean }>()
const money = new Intl.NumberFormat('en-US', {
  style: 'currency', currency: 'USD', minimumFractionDigits: 2, maximumFractionDigits: 2
})
function usd(value: number | null | undefined) {
  return value != null && Number.isFinite(value) ? money.format(value) : '—'
}

const { t, locale } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const logo = computed(() => sanitizeUrl(app.siteLogo || '', { allowRelative: true, allowDataUrl: true }) || '/logo.svg')
const orders = ref<PaymentOrder[]>([])
const loading = ref(false)
const failed = ref(false)

async function load() {
  if (loading.value) return
  loading.value = true
  failed.value = false
  try {
    const { data } = await paymentAPI.getMyOrders({ page: 1, page_size: 3 })
    orders.value = data.items.slice(0, 3)
  } catch {
    failed.value = true
  } finally {
    loading.value = false
  }
}
onMounted(load)
</script>

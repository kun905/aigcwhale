<template>
  <aside class="wh-funds-overview wh-stack">
    <section class="wh-balance-card">
      <div class="wh-between">
        <span class="wh-inline">
          <img :src="logo" alt="" />
          {{ app.siteName }}
        </span>
        <span class="wh-mono">USD</span>
      </div>
      <div>
        <div class="text-sm">{{ t('whale.available') }}</div>
        <strong>{{ usd(auth.user?.balance) }}</strong>
        <p v-if="auth.user?.frozen_balance" class="text-xs">{{ t('whale.frozen') }} · {{ usd(auth.user.frozen_balance) }}</p>
      </div>
    </section>
    <div class="wh-between wh-acct">
      <span class="wh-secondary">{{ t('payment.rechargeAccount') }}</span>
      <b>{{ auth.user?.username || auth.user?.email }}</b>
    </div>
    <div class="wh-border wh-history">
      <div class="wh-between">
        <h2 class="wh-title">{{ t('whale.recentOrders') }}</h2>
        <RouterLink to="/orders" class="wh-text-link">{{ t('whale.allOrders') }}<Icon name="chevronRight" size="sm" /></RouterLink>
      </div>
      <div v-if="loading" role="status" class="wh-empty">{{ t('common.loading') }}</div>
      <div v-else-if="failed" class="wh-empty">
        {{ t('whale.unavailable') }}
        <button type="button" class="wh-btn" @click="load">{{ t('whale.retry') }}</button>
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
import { ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore, useAppStore } from '@/stores'
import { paymentAPI } from '@/api/payment'
import type { PaymentOrder } from '@/types/payment'
import { sanitizeUrl } from '@/utils/url'
import { formatDateTimeToMinute } from '@/utils/format'
import { formatPaymentAmount } from '@/components/payment/currency'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import Icon from '@/components/icons/Icon.vue'
import { usd } from './format'

const { t, locale } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const logo = sanitizeUrl(app.siteLogo || '', { allowRelative: true, allowDataUrl: true }) || '/logo.svg'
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

<style scoped>
.wh-balance-card{
  display:flex;flex-direction:column;justify-content:space-between;gap:22px;
  border-radius:18px;padding:clamp(20px,2.5vw,31px);min-height:clamp(190px,17vw,245px);
  color:#fff;background-color:#0b303b;
  background-image:linear-gradient(90deg, #03181de6, #03181d70 68%, #06131a11),linear-gradient(0deg, #020a10a3, transparent 65%),url('./ocean.webp');
  background-size:cover;background-position:50% 48%
}
.wh-balance-card .wh-inline{font-size:17px;font-weight:600;letter-spacing:-.6px;overflow-wrap:anywhere}
.wh-balance-card img{width:29px;height:29px;object-fit:cover;border-radius:50%;filter:grayscale(1) brightness(1.3)}
.wh-balance-card strong{display:block;font-size:clamp(29px,3vw,39px);font-weight:570;letter-spacing:-1px;line-height:1.3;overflow-wrap:anywhere}
.wh-balance-card .wh-mono{font-size:13px}
.wh-acct{padding:0 2px;font-size:14px;overflow-wrap:anywhere}
.wh-acct .wh-secondary{flex:none}
.wh-acct b{font-weight:560;text-align:right}
.wh-order-item{display:grid;grid-template-columns:auto minmax(0,1fr) auto;align-items:center;gap:12px;min-height:70px;border-bottom:1px solid var(--wh-line);padding:10px 0}
.wh-order-item:last-child{border-bottom:0}
.wh-order-item b{font-size:14px;line-height:1.5;overflow-wrap:anywhere}
.wh-order-item .wh-payment-mark{display:grid;place-items:center;width:33px;height:33px;background:var(--wh-soft);color:var(--wh-sub);border-radius:10px}
.wh-history .wh-between{margin-bottom:5px}
@media(max-width:820px){.wh-history{display:none}.wh-balance-card{min-height:155px}.wh-funds-overview{gap:13px}}
</style>

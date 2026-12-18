<template>
  <AppLayout>
    <div class="launcher-shell mx-auto max-w-2xl space-y-6 pb-12">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <h1 class="text-xl font-semibold">AI Whale 启动器</h1>
        <a v-if="!ticket" href="/keys" class="btn btn-secondary">管理密钥与限额</a>
      </header>

      <div v-if="approved" class="card space-y-2 p-6" role="status">
        <h2 class="text-lg font-semibold">已授权这台电脑</h2>
        <p>请返回启动器选择本机 GPT 分组。连接成功后就可以关闭此页。</p>
      </div>
      <section v-else-if="ticket" class="card space-y-5 p-6" aria-labelledby="consent-title">
        <h2 id="consent-title" class="text-lg font-semibold">允许 Windows 启动器使用此账号？</h2>
        <div v-if="code" class="space-y-5">
          <div class="pair">
            <span>请核对启动器中的配对码</span>
            <strong>{{ code }}</strong>
            <span class="break-all">{{ auth.user?.email }}</span>
          </div>
          <p>仅在你刚刚发起登录且两处配对码一致时授权。请勿通过他人发来的链接授权。</p>
          <ul class="list-disc space-y-2 pl-5 text-sm leading-relaxed opacity-80">
            <li>授权有效期为 30 天。启动器可查看账号摘要、余额和今日消费。登录后在启动器内选择本机 GPT 分组，其他设备不受影响。</li>
            <li>模型请求中的提示词、代码或附件会发送至本站和所选分组的上游，按实际使用计费。请勿发送敏感内容。</li>
            <li>可在「API 密钥」中设置本机限额，或在「授权设备」中撤销。已经开始的请求仍会结算。</li>
          </ul>
          <div class="flex flex-wrap gap-3">
            <button class="btn btn-primary" :disabled="busy" @click="approve">
              配对码一致，允许登录
            </button>
            <a href="/launcher" class="btn btn-secondary">取消</a>
          </div>
        </div>
        <p v-else-if="!notice" role="status">正在核对授权请求…</p>
      </section>

      <p v-if="notice" class="card p-4 text-sm text-amber-700 dark:text-amber-300" role="alert">{{ notice }}</p>

      <section v-if="!ticket" class="card space-y-4 p-6" aria-label="授权设备">
        <div class="flex items-center justify-between gap-3">
          <h2 class="font-semibold">授权设备</h2>
          <button class="btn btn-secondary btn-sm" :disabled="busy" @click="refresh">刷新</button>
        </div>
        <p v-if="!busy && !devices.length" class="text-sm opacity-70">暂无授权设备。</p>
        <article v-for="device in devices" :key="device.id" class="device">
          <div class="min-w-0 space-y-1 break-words">
            <h3 class="font-medium">{{ device.name }}</h3>
            <p class="text-sm opacity-75">{{ device.group || '待在启动器中选组' }} · {{ device.connected ? '已连接' : '等待配对' }}</p>
            <p class="text-xs opacity-65">有效期至 {{ date(device.expires_at) }}</p>
            <p v-if="device.last_used_at" class="text-xs opacity-65">最近连接 {{ date(device.last_used_at) }}</p>
          </div>
          <button class="btn btn-secondary btn-sm shrink-0" :disabled="busy" @click="revoke(device)">撤销</button>
        </article>
      </section>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import { apiClient } from '@/api/client'
import { useAuthStore } from '@/stores/auth'

type Device = { id: number; name: string; group: string; connected: boolean; expires_at: string; last_used_at?: string }
const auth = useAuthStore()
const route = useRoute()
const ticket = ref('')
const code = ref('')
const devices = ref<Device[]>([])
const busy = ref(false)
const notice = ref('')
const approved = ref(false)
let generation = 0
const date = (value: string) => new Date(value).toLocaleString('zh-CN', { hour12: false })

async function loadDevices(current: number) {
  const { data } = await apiClient.get<Device[]>('/user/launcher/devices')
  if (current === generation) devices.value = data
}
async function refresh() {
  const current = ++generation
  busy.value = true
  notice.value = ''
  try {
    if (!ticket.value) {
      await loadDevices(current)
      return
    }
    const { data } = await apiClient.post<{ code: string }>('/user/launcher/preview', { ticket: ticket.value })
    if (current !== generation) return
    code.value = data.code
  } catch {
    if (current === generation) {
      code.value = ''
      notice.value = '无法读取授权信息，请刷新重试。如果配对码已过期，请从启动器重新登录。'
    }
  } finally {
    if (current === generation) busy.value = false
  }
}
async function approve() {
  if (busy.value || !code.value || approved.value || window.top !== window.self) return
  const current = generation
  busy.value = true
  notice.value = ''
  try {
    await apiClient.post('/user/launcher/approve', { ticket: ticket.value })
    if (current !== generation) return
    approved.value = true
  } catch (e) {
    if (current === generation) {
      notice.value = (e as { message?: string })?.message || '授权未完成，请重新登录。'
    }
  } finally {
    if (current === generation) busy.value = false
  }
}
async function revoke(device: Device) {
  if (busy.value || !window.confirm('撤销「' + device.name + '」的授权？该电脑将无法再发起新的模型请求。')) return
  const current = generation
  busy.value = true
  notice.value = ''
  try {
    await apiClient.delete('/user/launcher/devices/' + device.id)
    await loadDevices(current)
  } catch {
    if (current === generation) notice.value = '暂时无法确认撤销结果，请刷新重试。'
  } finally {
    if (current === generation) busy.value = false
  }
}
watch(() => [route.query.ticket, auth.user?.id] as const, ([value]) => {
  ticket.value = typeof value === 'string' ? value : ''
  approved.value = false
  code.value = ''
  devices.value = []
  void refresh()
}, { immediate: true })
</script>

<style scoped>
.pair { display: grid; justify-items: center; gap: 8px; padding: 24px 12px; border-radius: 18px; background: rgb(101 155 145 / 12%); font-size: 14px; }
.pair strong { font: 600 clamp(24px, 5vw, 34px) ui-monospace, monospace; letter-spacing: 0.08em; }
.device { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding-top: 16px; border-top: 1px solid rgb(128 128 128 / 20%); }
</style>

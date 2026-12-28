<template>
  <div class="mb-3 rounded-lg border border-gray-200 p-3 dark:border-dark-600">
    <div class="flex flex-wrap items-center gap-2">
      <button
        type="button"
        class="btn btn-secondary text-sm"
        data-testid="runninghub-video-preset"
        @click="apply"
      >
        {{ t('admin.groups.runningHubVideo.preset') }}
      </button>
      <span v-if="active" class="text-xs font-medium text-green-700 dark:text-green-400">
        {{ t('admin.groups.runningHubVideo.active', { count: selected.length }) }}
      </span>
    </div>
    <p class="mt-2 text-xs leading-5 text-gray-600 dark:text-gray-300">
      {{ t('admin.groups.runningHubVideo.hint') }}
    </p>
    <p
      v-if="allowlist.enabled && hasVideoModel && !active"
      role="status"
      class="mt-1 text-xs text-amber-700 dark:text-amber-400"
    >
      {{ mediaEnabled ? t('admin.groups.runningHubVideo.mixed') : t('admin.groups.runningHubVideo.mediaRequired') }}
    </p>
    <template v-if="active">
      <p class="mt-1 text-xs leading-5 text-gray-600 dark:text-gray-300">
        {{ t('admin.groups.runningHubVideo.billing') }}
      </p>
      <p class="mt-1 text-xs leading-5 text-gray-600 dark:text-gray-300">
        {{ t('admin.groups.runningHubVideo.setup') }}
        <code class="select-all break-all">https://www.runninghub.ai/openapi/v2</code>
      </p>
      <p class="mt-1 text-xs leading-5 text-gray-600 dark:text-gray-300">
        {{ t('admin.groups.runningHubVideo.limits') }}
      </p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { buildModelAllowlistConfig, type ModelAllowlistState } from '@/views/admin/groupModelAllowlist'

const props = defineProps<{ allowlist: ModelAllowlistState; mediaEnabled: boolean }>()
const emit = defineEmits<{ apply: [models: string[]] }>()
const { t } = useI18n()

const models = [
  'rh-seedance-2.0-mini',
  'rh-seedance-2.0-fast',
  'rh-seedance-2.0',
  'rh-seedance-2.5',
  'rh-seedance-2.5-flash',
  'rh-seedance-2.6',
  'rh-seedance-2.6-flash',
]
const selected = computed(() => buildModelAllowlistConfig(props.allowlist).models)
const hasVideoModel = computed(() => selected.value.some(id => models.includes(id)))
const active = computed(() => props.mediaEnabled && props.allowlist.enabled &&
  selected.value.length > 0 && selected.value.every(id => models.includes(id)))

function apply() {
  // 未启用白名单时，候选模型默认全选，不能据此判断用户曾保存过白名单。
  const existing = props.allowlist.savedModels.length > 0 ||
    (props.allowlist.enabled && selected.value.length > 0)
  if (existing && !window.confirm(t('admin.groups.runningHubVideo.confirm'))) return
  emit('apply', [...models])
}
</script>

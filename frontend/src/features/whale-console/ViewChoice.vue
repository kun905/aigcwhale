<template>
  <div class="wh-view-toolbar">
    <slot />
    <div class="wh-tabs">
      <button type="button" class="wh-tab" :aria-pressed="!table" @click="table = false">
        <Icon name="grid" size="sm" />{{ t('whale.focusView') }}
      </button>
      <button type="button" class="wh-tab" :aria-pressed="table" @click="table = true">
        <Icon name="filter" size="sm" />{{ t('whale.tableView') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'

const table = defineModel<boolean>({ required: true })
const { t } = useI18n()
</script>

<style scoped>
.wh-view-toolbar{display:flex;flex-wrap:wrap;gap:12px;align-items:center;justify-content:flex-end;margin-bottom:18px}
@media(min-width:900px){
 .wh-view-toolbar{margin-top:-62px;margin-bottom:24px;pointer-events:none}
 .wh-view-toolbar>*{pointer-events:auto}
}
@media(min-width:900px) and (max-width:1080px){.wh-subnav+.wh-view-toolbar{margin-top:0;margin-bottom:15px}}
@media(max-width:899px){.wh-view-toolbar{justify-content:space-between}}
</style>

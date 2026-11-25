<template>
  <div class="grid grid-cols-2 gap-3 sm:grid-cols-3" :class="aggregate ? 'xl:grid-cols-4' : 'xl:grid-cols-6'">
    <label v-for="field in fields.filter(field => !aggregate || (field.key !== 'rpm' && field.key !== 'concurrency'))" :key="field.key" class="block">
      <span class="input-label">{{ t('workspace.' + field.key) }}</span>
      <input v-model.number="model[field.key]" type="number" min="0" :max="field.max" :step="field.step" class="input" placeholder="0" />
    </label>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { WorkspaceLimits } from '@/api/admin/customerWorkspace'

defineProps<{ aggregate?: boolean }>()
const model = defineModel<WorkspaceLimits>({ required: true })
const { t } = useI18n()
const fields = [
  { key: 'rpm', max: 1e7, step: 1 },
  { key: 'tpm', max: 1e10, step: 1 },
  { key: 'concurrency', max: 1e6, step: 1 },
  { key: 'spend_5h', max: 1e8, step: 0.01 },
  { key: 'spend_day', max: 1e8, step: 0.01 },
  { key: 'spend_month', max: 1e8, step: 0.01 },
] as const
</script>

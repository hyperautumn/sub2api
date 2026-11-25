<template>
  <div v-if="meters.length" class="overflow-x-auto">
    <table class="w-full text-left text-sm tabular-nums">
      <thead class="bg-gray-50 text-xs text-gray-500 dark:bg-dark-800 dark:text-dark-300">
        <tr>
          <th scope="col" class="px-3 py-2 font-medium">{{ t('workspace.model') }}</th>
          <th v-for="field in fields" :key="field" scope="col" class="whitespace-nowrap px-3 py-2 font-medium">{{ t('workspace.' + field) }}</th>
        </tr>
      </thead>
      <tbody class="divide-y divide-gray-100 dark:divide-dark-700">
        <tr v-for="{ scope, used } in meters" :key="scope.scope + (scope.model ?? '')">
          <th scope="row" class="whitespace-nowrap px-3 py-2.5 font-medium">{{ scope.model || t('workspace.totalScope') }}</th>
          <td v-for="field in fields" :key="field" class="whitespace-nowrap px-3 py-2.5">
            <span v-if="scope.limits[field] > 0" :class="{ 'text-red-600 dark:text-red-400': used[field] >= scope.limits[field] }">
              {{ value(field, used[field]) }} / {{ value(field, scope.limits[field]) }}
            </span>
            <span v-else class="text-gray-400">—</span>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { WorkspaceMeter } from '@/api/admin/customerWorkspace'
import { amount } from './workspaceFormat'
defineProps<{ meters: WorkspaceMeter[] }>()
const { t } = useI18n()
const fields = ['rpm', 'tpm', 'concurrency', 'spend_5h', 'spend_day', 'spend_month'] as const
function value(field: typeof fields[number], count: number) {
  return field.startsWith('spend') ? amount(count, 4) : count.toLocaleString()
}
</script>

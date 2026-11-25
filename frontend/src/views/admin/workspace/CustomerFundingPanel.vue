<template>
  <div class="space-y-4">
    <div class="grid gap-3 sm:grid-cols-2">
      <section class="card p-4">
        <h2 class="text-sm text-gray-500">{{ t('admin.users.columns.balance') }}</h2>
        <p class="mt-1 text-xl font-semibold tabular-nums">{{ amount(user.balance) }}</p>
      </section>
      <section class="card p-4">
        <h2 class="text-sm text-gray-500">{{ t('workspace.fundingTotal') }}</h2>
        <p class="mt-1 text-xl font-semibold tabular-nums">{{ recharged === undefined ? '—' : amount(recharged) }}</p>
      </section>
    </div>
    <section class="card">
      <div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 p-4 dark:border-dark-700">
        <h2 class="font-semibold">{{ t('workspace.funding') }}</h2>
        <div class="flex flex-wrap items-center gap-2">
          <button type="button" class="btn btn-secondary" :disabled="exporting" @click="download">{{ t('workspace.exportRecords') }}</button>
          <button type="button" class="btn btn-secondary" @click="emit('withdraw')">{{ t('workspace.withdraw') }}</button>
          <button type="button" class="btn btn-primary" @click="emit('deposit')">{{ t('admin.users.deposit') }}</button>
        </div>
      </div>
      <p v-if="error" class="p-4 text-sm text-red-600 dark:text-red-400" role="alert">{{ error }}</p>
      <DataTable :columns="columns" :data="items" :loading="loading" row-key="id">
        <template #cell-used_at="{ row }">{{ formatDateTime(row.used_at ?? row.created_at) }}</template>
        <template #cell-type="{ value }">{{ typeLabel(value) }}</template>
        <template #cell-value="{ row }">
          <span class="font-medium tabular-nums" :class="{ 'text-emerald-700 dark:text-emerald-300': row.value > 0 && row.type.includes('balance') }">
            {{ row.type.includes('balance') ? amount(row.value) : row.value }}
          </span>
        </template>
        <template #empty><p class="p-4 text-sm text-gray-500">{{ t('workspace.historyEmpty') }}</p></template>
      </DataTable>
      <Pagination v-if="total > pageSize" v-model:page="page" :total="total" :page-size="pageSize" :show-page-size-selector="false" />
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { BalanceHistoryItem } from '@/api/admin/users'
import type { AdminUser } from '@/types'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'
import { amount, collectPages, exportCsv } from './workspaceFormat'

const props = defineProps<{ user: AdminUser; version: number }>()
const emit = defineEmits<{ deposit: []; withdraw: [] }>()
const { t } = useI18n()
const items = ref<BalanceHistoryItem[]>([])
const total = ref(0)
const recharged = ref<number>()
const loading = ref(false)
const exporting = ref(false)
const error = ref('')
const page = ref(1)
const pageSize = 20
let exportRequest: AbortController | undefined
const typeLabels: Record<string, string> = {
  balance: 'typeBalance', affiliate_balance: 'typeAffiliateBalance', admin_balance: 'typeAdminBalance',
  concurrency: 'typeConcurrency', admin_concurrency: 'typeAdminConcurrency', subscription: 'typeSubscription',
}
const columns = computed(() => [
  { key: 'used_at', label: t('workspace.requestTime') }, { key: 'type', label: t('workspace.historyType') },
  { key: 'value', label: t('workspace.fundingChange') }, { key: 'notes', label: t('admin.users.columns.notes') },
])
function typeLabel(type: string) {
  return typeLabels[type] ? t('admin.users.' + typeLabels[type]) : type
}
watch(() => [props.user.id, props.version, page.value] as const, async ([id, _, nextPage], _previous, onCleanup) => {
  let active = true
  onCleanup(() => { active = false })
  loading.value = true
  error.value = ''
  try {
    const result = await adminAPI.users.getUserBalanceHistory(id, nextPage, pageSize)
    if (active) { items.value = result.items; total.value = result.total; recharged.value = result.total_recharged }
  } catch (err) {
    if (active) error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (active) loading.value = false
  }
}, { immediate: true })
onBeforeUnmount(() => exportRequest?.abort())
async function download() {
  if (exporting.value) return
  const id = props.user.id
  const request = new AbortController()
  exportRequest = request
  exporting.value = true
  try {
    const history = await collectPages(page => adminAPI.users.getUserBalanceHistory(id, page, 100), request.signal)
    if (!request.signal.aborted) exportCsv('balance-' + id + '.csv', columns.value.map(column => column.label),
      history.map(row => [row.used_at ?? row.created_at, typeLabel(row.type), row.value, row.notes ?? '']))
  } catch (err) {
    if (!request.signal.aborted) error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    exporting.value = false
    exportRequest = undefined
  }
}
</script>

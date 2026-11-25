<template>
  <AppLayout>
    <div class="space-y-5">
      <RouterLink :to="{ name: 'AdminGroupWorkspace' }" class="text-sm font-medium text-primary-600 dark:text-primary-400">
        ← {{ t('nav.groupWorkspace') }}
      </RouterLink>
      <div class="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 class="text-2xl font-semibold">{{ group?.name ?? t('workspace.groupDetail') }}</h1>
          <p v-if="group" class="mt-1 text-sm text-gray-500 dark:text-dark-400">{{ group.platform }} · #{{ group.id }}</p>
        </div>
        <button type="button" class="btn btn-secondary" :disabled="loading" @click="revision++">{{ t('common.refresh') }}</button>
      </div>
      <p v-if="error || accountsError" role="alert" class="rounded-lg bg-red-50 p-3 text-sm text-red-700 dark:bg-red-900/20 dark:text-red-300">{{ error || accountsError }}</p>
      <div v-if="group" class="grid gap-3 sm:grid-cols-3">
        <section class="card p-4">
          <h2 class="text-sm text-gray-500 dark:text-dark-400">{{ t('workspace.throughputs') }}</h2>
          <GroupCapacityBadge v-if="capacity" class="mt-2" :concurrency-used="capacity.concurrency_used" :concurrency-max="capacity.concurrency_max"
            :sessions-used="capacity.sessions_used" :sessions-max="capacity.sessions_max" :rpm-used="capacity.rpm_used" :rpm-max="capacity.rpm_max" />
          <p v-else class="mt-2">—</p>
        </section>
        <section class="card p-4">
          <h2 class="text-sm text-gray-500 dark:text-dark-400">{{ t('workspace.baseUsageToday') }}</h2>
          <p class="mt-2 text-xl font-semibold tabular-nums">{{ stats ? amount(stats.total_cost, 4) : '—' }}</p>
        </section>
        <section class="card p-4">
          <h2 class="text-sm text-gray-500 dark:text-dark-400">{{ t('workspace.accountQuota') }}</h2>
          <p class="mt-2 text-xl font-semibold tabular-nums">{{ pageQuota }}</p>
        </section>
      </div>
      <section v-if="group" class="card overflow-hidden">
        <div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 px-4 py-3 dark:border-dark-700">
          <div>
            <h2 class="font-semibold">{{ t('workspace.windows') }}</h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">{{ t('workspace.refreshWindowsHint') }}</p>
          </div>
          <button type="button" class="btn btn-secondary" :disabled="windowsLoading || loading || !accounts.length" @click="loadWindows">
            {{ t('workspace.refreshWindows') }}
          </button>
        </div>
        <p v-if="windowsError" role="alert" class="px-4 py-3 text-sm text-red-600 dark:text-red-400">{{ windowsError }}</p>
        <div v-if="Object.keys(windows).length" class="grid grid-cols-2 gap-3 p-4">
          <div v-for="window in windowFields" :key="window.field" class="rounded-lg bg-gray-50 p-3 dark:bg-dark-800">
            <p class="text-sm text-gray-500 dark:text-dark-400">{{ window.label }} · {{ t('workspace.sampledAccounts') }}</p>
            <p class="mt-1 font-semibold tabular-nums">{{ averages[window.field].value }}</p>
            <p class="mt-1 text-xs text-gray-500">{{ t('workspace.sampleCoverage', { count: averages[window.field].count, total: accounts.length }) }}</p>
          </div>
        </div>
        <DataTable :columns="columns" :data="accounts" :loading="loading" row-key="id">
          <template #cell-name="{ row }">
            <p class="font-medium">{{ row.name }}</p>
            <p class="text-xs text-gray-500">{{ row.platform }} · #{{ row.id }}</p>
          </template>
          <template #cell-status="{ row }">
            <span class="badge" :class="row.status === 'active' && row.schedulable ? 'badge-success' : 'badge-gray'">
              {{ t('admin.accounts.status.' + row.status) }}
            </span>
          </template>
          <template #cell-quota="{ row }">{{ formatQuota(row.quota_limit, row.quota_used) }}</template>
          <template v-for="window in windowFields" :key="window.field" #[window.slot]="{ row }">
            <div v-if="windows[row.id]?.[window.field]" class="min-w-28 space-y-1">
              <GroupUsageWindowMeter :window="window.label" :value="windows[row.id][window.field]!.utilization" compact />
              <GroupWindowResetCountdown
                v-if="windows[row.id][window.field]!.resets_at"
                :resets-at="windows[row.id][window.field]!.resets_at!"
                :utilization="windows[row.id][window.field]!.utilization"
              />
            </div>
            <span v-else class="text-xs text-gray-500" :title="windowErrors[row.id]">{{ windowsLoading ? '…' : t('workspace.noWindowData') }}</span>
          </template>
        </DataTable>
        <Pagination v-if="total > pageSize" v-model:page="page" :total="total" :page-size="pageSize" :show-page-size-selector="false" />
      </section>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { AdminUsageStatsResponse } from '@/api/admin/usage'
import type { AccountListItem, AccountUsageInfo, AdminGroup } from '@/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import GroupCapacityBadge from '@/components/common/GroupCapacityBadge.vue'
import Pagination from '@/components/common/Pagination.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { amount, collectPages } from './workspaceFormat'
import GroupUsageWindowMeter from './GroupUsageWindowMeter.vue'
import GroupWindowResetCountdown from './GroupWindowResetCountdown.vue'

const { t } = useI18n()
const route = useRoute()
const groupId = computed(() => Number(route.params.id))
const group = ref<AdminGroup>()
const stats = ref<AdminUsageStatsResponse>()
type GroupCapacity = Awaited<ReturnType<typeof adminAPI.groups.getCapacitySummary>>[number]
const capacity = ref<GroupCapacity>()
const groupAccounts = ref<AccountListItem[]>([])
const windows = ref<Record<string, AccountUsageInfo>>({})
const windowErrors = ref<Record<string, string>>({})
const windowsLoading = ref(false)
const windowsError = ref('')
const error = ref('')
const accountsError = ref('')
const loading = ref(false)
const page = ref(1)
const pageSize = 20
const accounts = computed(() => groupAccounts.value.slice((page.value - 1) * pageSize, page.value * pageSize))
const total = computed(() => groupAccounts.value.length)
const revision = ref(0)
let snapshotVersion = 0

const windowFields = [
  { field: 'five_hour', label: '5h', slot: 'cell-five_hour' },
  { field: 'seven_day', label: '7d', slot: 'cell-seven_day' },
] as const
const columns = computed(() => [
  { key: 'name', label: t('nav.accounts') },
  { key: 'status', label: t('common.status') },
  { key: 'quota', label: t('workspace.remaining') + ' / USD' },
  ...windowFields.map(window => ({ key: window.field, label: window.label + ' · ' + t('workspace.utilization') })),
])

function percent(value: number) {
  return new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 }).format(value) + '%'
}
function formatQuota(limit?: number | null, used?: number | null) {
  return limit && limit > 0 ? amount(Math.max(0, limit - (used ?? 0))) + ' / ' + amount(limit) : '—'
}
const pageQuota = computed(() => {
  const eligible = groupAccounts.value.filter(account => account.status !== 'inactive' && (account.quota_limit ?? 0) > 0)
  if (!eligible.length) return '—'
  const limit = eligible.reduce((sum, account) => sum + (account.quota_limit ?? 0), 0)
  const left = eligible.reduce((sum, account) => sum + Math.max(0, (account.quota_limit ?? 0) - (account.quota_used ?? 0)), 0)
  return amount(left) + ' / ' + amount(limit)
})
const averages = computed(() => {
  function average(field: 'five_hour' | 'seven_day') {
    const values = accounts.value
      .filter(account => account.status !== 'inactive')
      .map(account => windows.value[account.id]?.[field]?.utilization)
      .filter((value): value is number => typeof value === 'number' && Number.isFinite(value))
    return { value: values.length ? percent(values.reduce((sum, value) => sum + Math.max(0, value), 0) / values.length) : '—', count: values.length }
  }
  return { five_hour: average('five_hour'), seven_day: average('seven_day') }
})

watch(groupId, () => { page.value = 1; group.value = undefined })
watch([groupId, revision], async ([id], _, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  error.value = ''
  const [details, totals, caps] = await Promise.allSettled([
    adminAPI.groups.getById(id),
    adminAPI.usage.getStats({ group_id: id, period: 'today' }),
    adminAPI.groups.getCapacitySummary(),
  ])
  if (!current) return
  if (details.status === 'fulfilled') group.value = details.value
  else error.value = extractApiErrorMessage(details.reason, t('common.error'))
  stats.value = totals.status === 'fulfilled' ? totals.value : undefined
  capacity.value = caps.status === 'fulfilled' ? caps.value.find(row => row.group_id === id) : undefined
}, { immediate: true })
function clearWindows() {
  snapshotVersion++
  windows.value = {}
  windowErrors.value = {}
  windowsLoading.value = false
  windowsError.value = ''
}
watch(page, clearWindows)
watch([groupId, revision], async ([id], _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  clearWindows()
  loading.value = true
  groupAccounts.value = []
  accountsError.value = ''
  try {
    const result = await collectPages(nextPage => adminAPI.accounts.list(
      nextPage, 100, { group: String(id), lite: '1' }, { signal: controller.signal },
    ), controller.signal)
    if (!controller.signal.aborted) {
      groupAccounts.value = result
      page.value = Math.min(page.value, Math.max(1, Math.ceil(result.length / pageSize)))
    }
  } catch (err) {
    if (!controller.signal.aborted) accountsError.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}, { immediate: true })
async function loadWindows() {
  const version = ++snapshotVersion
  windowsLoading.value = true
  windowsError.value = ''
  try {
    const result = await adminAPI.accounts.getBatchUsage(accounts.value.map(account => account.id))
    if (version !== snapshotVersion) return
    windows.value = result.usage
    windowErrors.value = result.errors
  } catch (err) {
    if (version === snapshotVersion) windowsError.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (version === snapshotVersion) windowsLoading.value = false
  }
}
</script>


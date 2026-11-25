<template>
  <div class="space-y-4">
    <section class="card p-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <h2 class="font-semibold">{{ t('workspace.billing') }}</h2>
        <span class="text-xs text-gray-500">{{ timezone }} · USD</span>
      </div>
      <div class="mt-3 flex flex-wrap items-end gap-3">
        <div class="inline-flex gap-1 rounded-lg bg-gray-100 p-1 dark:bg-dark-700">
          <button v-for="scope in scopes" :key="scope" type="button" class="rounded px-3 py-1.5 text-sm"
            :class="scope === preset ? 'bg-white font-medium shadow-sm dark:bg-dark-600' : 'text-gray-500'"
            :aria-pressed="scope === preset" @click="setPeriod(scope)">{{ t('workspace.' + scope) }}</button>
        </div>
        <label class="block"><span class="input-label">{{ t('workspace.startDate') }}</span><input v-model="start" type="date" class="input" :max="end" @change="preset = null" /></label>
        <label class="block"><span class="input-label">{{ t('workspace.endDate') }}</span><input v-model="end" type="date" class="input" :min="start" @change="preset = null" /></label>
        <label class="block max-w-full">
          <span class="input-label">API Key</span>
          <select v-model.number="keyId" class="input">
            <option :value="0">{{ t('workspace.allKeys') }}</option>
            <option v-for="key in keyOptions" :key="key.id" :value="key.id">{{ key.name }} · #{{ key.id }}</option>
          </select>
        </label>
      </div>
    </section>

    <section class="card">
      <div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 p-4 dark:border-dark-700">
        <div class="flex gap-1 rounded-lg bg-gray-100 p-1 dark:bg-dark-700">
          <button v-for="section in sections" :key="section" type="button" class="rounded px-3 py-1.5 text-sm"
            :class="section === view ? 'bg-white font-medium shadow-sm dark:bg-dark-600' : 'text-gray-500'"
            :aria-pressed="section === view" @click="view = section">{{ t('workspace.' + section) }}</button>
        </div>
        <div class="flex flex-wrap gap-2">
          <button type="button" class="btn btn-secondary" :disabled="!rangeValid || exporting" @click="download(true)">{{ t('workspace.exportSummary') }}</button>
          <button type="button" class="btn btn-secondary" :disabled="!rangeValid || exporting" @click="download(false)">{{ t('workspace.exportDetails') }}</button>
        </div>
      </div>
      <p v-if="error || !rangeValid" role="alert" class="p-4 text-sm text-red-600 dark:text-red-400">{{ error || t('workspace.invalidRange') }}</p>
      <p v-if="exporting" role="status" class="px-4 pt-3 text-xs text-gray-500">{{ t('workspace.exporting') }}</p>
      <template v-if="view === 'usageSummary'">
        <dl class="grid gap-4 p-4 sm:grid-cols-2 xl:grid-cols-4">
          <div v-for="metric in totals" :key="metric.label" class="rounded-lg bg-gray-50 p-4 dark:bg-dark-800">
            <dt class="text-sm text-gray-500">{{ metric.label }}</dt>
            <dd class="mt-1 text-lg font-semibold tabular-nums">{{ metric.value }}</dd>
          </div>
        </dl>
        <DataTable :columns="summaryColumns" :data="summaryRows" :loading="loading" row-key="api_key_id">
          <template #cell-key_name="{ row }">{{ row.key_name || '#' + row.api_key_id }}</template>
          <template #cell-base_cost="{ value }">{{ amount(value, 4) }}</template>
          <template #cell-charged="{ value }"><strong class="tabular-nums">{{ amount(value, 4) }}</strong></template>
        </DataTable>
      </template>
      <template v-else>
        <DataTable :columns="columns" :data="rows" :loading="loading" row-key="id">
          <template #cell-created_at="{ value }">{{ formatDateTime(value) }}</template>
          <template #cell-key_name="{ row }">{{ row.key_name || '#' + row.api_key_id }}</template>
          <template #cell-base_cost="{ value }">{{ amount(value, 4) }}</template>
          <template #cell-discount="{ value }">{{ value == null ? '—' : value + '×' }}</template>
          <template #cell-charged="{ value }"><strong class="tabular-nums">{{ amount(value, 4) }}</strong></template>
        </DataTable>
        <Pagination v-if="total > pageSize" v-model:page="page" :total="total" :page-size="pageSize" :show-page-size-selector="false" />
      </template>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { customerWorkspaceAPI, type WorkspaceBillAmounts, type WorkspaceBillRow, type WorkspaceBillTotal } from '@/api/admin/customerWorkspace'
import { managedKeysAPI } from '@/api/admin/managedKeys'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { amount, collectPages, exportCsv } from './workspaceFormat'

const props = defineProps<{ userId: number }>()
const { t } = useI18n()
const scopes = ['day', 'week', 'month'] as const
type Scope = typeof scopes[number]
const sections = ['usageSummary', 'usageDetails'] as const
const view = ref<typeof sections[number]>('usageSummary')
const preset = ref<Scope | null>('month')
const timezone = 'Asia/Singapore'
const periodFormatter = new Intl.DateTimeFormat('en-CA', { timeZone: timezone, year: 'numeric', month: '2-digit', day: '2-digit' })
const rowFormatter = new Intl.DateTimeFormat(undefined, { timeZone: timezone, dateStyle: 'short', timeStyle: 'medium' })
function singaporeDate(date: Date) {
  const fields = Object.fromEntries(periodFormatter.formatToParts(date).map(({ type, value }) => [type, value]))
  return fields.year + '-' + fields.month.padStart(2, '0') + '-' + fields.day.padStart(2, '0')
}
function formatDateTime(value: string) { return rowFormatter.format(new Date(value)) }
const start = ref('')
const end = ref('')
const keyId = ref(0)
const keyOptions = ref<{ id: number; name: string }[]>([])
const summaryRows = ref<WorkspaceBillTotal[]>([])
const rows = ref<WorkspaceBillRow[]>([])
const page = ref(1)
const pageSize = 20
const total = ref(0)
const loading = ref(false)
const exporting = ref(false)
const error = ref('')
let exportRequest: AbortController | undefined
const rangeValid = computed(() => start.value !== '' && end.value !== '' && start.value <= end.value)
const filters = computed(() => ({
  user_id: props.userId, api_key_id: keyId.value || undefined, start_date: start.value, end_date: end.value,
}))
const tokenFields = [
  { key: 'input_tokens', label: 'workspace.inputTokens' },
  { key: 'output_tokens', label: 'workspace.outputTokens' },
  { key: 'cache_creation_tokens', label: 'workspace.cacheWriteTokens' },
  { key: 'cache_read_tokens', label: 'workspace.cacheReadTokens' },
] as const
const tokenColumns = computed(() => tokenFields.map(({ key, label }) => ({
  key, label: t(label), formatter: (value: number) => (value ?? 0).toLocaleString(),
})))
function tokenValues(row: WorkspaceBillAmounts) {
  return tokenFields.map(({ key }) => row[key] ?? 0)
}
const totals = computed(() => {
  const sum = summaryRows.value.reduce((acc, row) => ({
    charged: acc.charged + row.charged, base: acc.base + row.base_cost,
    requests: acc.requests + row.requests,
    tokens: acc.tokens + tokenValues(row).reduce((sum, value) => sum + value, 0),
  }), { charged: 0, base: 0, requests: 0, tokens: 0 })
  return [
    { label: t('workspace.userCharges'), value: amount(sum.charged, 4) },
    { label: t('workspace.baseBeforeDiscount'), value: amount(sum.base, 4) },
    { label: t('workspace.requests'), value: sum.requests.toLocaleString() },
    { label: t('workspace.totalTokens'), value: sum.tokens.toLocaleString() },
  ]
})
const moneyColumns = computed(() => [
  { key: 'base_cost', label: t('workspace.baseBeforeDiscount') },
  { key: 'charged', label: t('workspace.userCharges') },
])
const columns = computed(() => [
  { key: 'created_at', label: t('workspace.requestTime') }, { key: 'key_name', label: 'API Key' },
  { key: 'model', label: t('workspace.model') },
  ...tokenColumns.value,
  { key: 'discount', label: t('workspace.discount') }, ...moneyColumns.value,
])
const summaryColumns = computed(() => [
  { key: 'key_name', label: 'API Key' }, { key: 'requests', label: t('workspace.requests') },
  ...tokenColumns.value, ...moneyColumns.value,
])

function setPeriod(scope: Scope) {
  end.value = singaporeDate(new Date())
  const first = new Date(end.value + 'T00:00:00Z')
  if (scope === 'month') first.setUTCDate(1)
  if (scope === 'week') first.setUTCDate(first.getUTCDate() - (first.getUTCDay() + 6) % 7)
  start.value = first.toISOString().slice(0, 10)
  preset.value = scope
}
setPeriod('month')

watch(() => props.userId, async (id, _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  try {
    const keys = await collectPages(page => managedKeysAPI.list(id, page, 100, controller.signal), controller.signal)
    if (!controller.signal.aborted) keyOptions.value = keys.map(({ id, name }) => ({ id, name }))
  } catch (err) {
    if (!controller.signal.aborted) error.value = extractApiErrorMessage(err, t('common.error'))
  }
}, { immediate: true })
watch(filters, () => { page.value = 1; exportRequest?.abort() })
watch([filters, view, page], async ([query, section, currentPage], _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  error.value = ''
  if (!rangeValid.value) {
    loading.value = false
    summaryRows.value = []
    rows.value = []
    total.value = 0
    return
  }
  loading.value = true
  try {
    if (section === 'usageSummary') {
      summaryRows.value = []
      const result = await customerWorkspaceAPI.billing(query.user_id, { ...query, view: 'summary' }, controller.signal)
      if (!controller.signal.aborted) summaryRows.value = result.by_key ?? []
    } else {
      rows.value = []
      const result = await customerWorkspaceAPI.billing(query.user_id, { ...query, page: currentPage, page_size: pageSize }, controller.signal)
      if (!controller.signal.aborted) { rows.value = result.rows; total.value = result.total }
    }
  } catch (err) {
    if (!controller.signal.aborted) error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}, { immediate: true })
onBeforeUnmount(() => exportRequest?.abort())

async function download(summary: boolean) {
  if (!rangeValid.value || exporting.value) return
  const query = filters.value
  const request = new AbortController()
  exportRequest = request
  exporting.value = true
  error.value = ''
  try {
    const suffix = query.user_id + '-' + query.start_date + '_' + query.end_date + '.csv'
    const usageColumns = [...tokenColumns.value.map(column => column.label), ...moneyColumns.value.map(column => column.label)]
    if (summary) {
      const result = await customerWorkspaceAPI.billing(query.user_id, { ...query, view: 'summary' }, request.signal)
      if (request.signal.aborted) return
      exportCsv('billing-' + suffix, ['Key ID', 'API Key', t('workspace.requests'), ...usageColumns],
        (result.by_key ?? []).map(row => [row.api_key_id, row.key_name, row.requests, ...tokenValues(row), row.base_cost, row.charged]))
    } else {
      const usage = await collectPages(async page => {
        const result = await customerWorkspaceAPI.billing(query.user_id, { ...query, page, page_size: 100 }, request.signal)
        return { items: result.rows, total: result.total, page, page_size: 100, pages: Math.ceil(result.total / 100) }
      }, request.signal)
      if (request.signal.aborted) return
      exportCsv('usage-' + suffix, [t('workspace.requestTime'), 'Request ID', 'Key ID', 'API Key', t('workspace.model'), ...usageColumns, t('workspace.discount')],
        usage.map(row => [row.created_at, row.request_id, row.api_key_id, row.key_name, row.model, ...tokenValues(row), row.base_cost, row.charged, row.discount ?? '']))
    }
  } catch (err) {
    if (!request.signal.aborted) error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    exporting.value = false
    exportRequest = undefined
  }
}
</script>

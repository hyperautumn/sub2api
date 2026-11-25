<template>
  <section class="card">
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 p-4 dark:border-dark-700">
      <h2 class="font-semibold">{{ t('workspace.keys') }}</h2>
      <div class="flex flex-wrap items-center gap-2">
        <button type="button" class="btn btn-secondary" :disabled="loading" @click="revision++">{{ t('common.refresh') }}</button>
        <button type="button" class="btn btn-secondary" :disabled="groupsLoading || submitting" @click="openBatch()">{{ t('workspace.createKeysBatch') }}</button>
        <button type="button" class="btn btn-primary" :disabled="groupsLoading" @click="editKey()">{{ t('workspace.createKey') }}</button>
      </div>
    </div>
    <div v-if="selectedRows.length" class="flex flex-wrap items-center gap-2 border-b border-gray-100 bg-gray-50 px-4 py-2 dark:border-dark-700 dark:bg-dark-800">
      <span class="mr-1 text-sm tabular-nums text-gray-600 dark:text-dark-300">{{ t('workspace.selectedKeys', { count: selectedRows.length }) }}</span>
      <button type="button" class="btn btn-secondary text-xs" :disabled="loading || selectedRows.some(key => !key.key)" @click="copyKeys(selectedRows)">{{ t('workspace.copyKeysBatch') }}</button>
      <button type="button" class="btn btn-secondary text-xs" :disabled="loading || submitting" @click="openBatch(selectedRows)">{{ t('workspace.duplicateKeysBatch') }}</button>
      <button type="button" class="btn btn-ghost text-xs" @click="selectedKeys = []">{{ t('workspace.clearKeySelection') }}</button>
    </div>
    <p v-if="error" class="p-4 text-sm text-red-600 dark:text-red-400" role="alert">{{ error }}</p>
    <DataTable v-model:selected-keys="selectedKeys" :columns="columns" :data="keys" :loading="loading" selectable row-key="id">
      <template #cell-name="{ row }">
        <p class="font-medium">{{ row.name }}</p>
        <div class="mt-1 flex items-center gap-1.5">
          <span class="font-mono text-xs text-gray-500">#{{ row.id }} · ••••{{ row.key?.slice(-4) }}</span>
          <button v-if="row.key" type="button" class="btn btn-ghost p-1" :aria-label="t('workspace.copyKey')" :title="t('workspace.copyKey')" @click="copyKeys([row])">
            <Icon name="copy" size="sm" />
          </button>
        </div>
      </template>
      <template #cell-group="{ row }">
        {{ row.group?.name ?? (row.group_id ? '#' + row.group_id : t('workspace.unbound')) }}
      </template>
      <template #cell-status="{ row }">
        <span class="badge" :class="row.status === 'active' ? 'badge-success' : 'badge-gray'">
          {{ t('workspace.keyStatuses.' + row.status) }}
        </span>
      </template>
      <template #header-limits>
        <span>
          {{ t('workspace.keyUsageAndLimits') }}
          <span class="mt-0.5 block text-[11px] font-normal normal-case">{{ t('workspace.usedAndLimit') }}</span>
        </span>
      </template>
      <template #cell-limits="{ row }">
        <dl class="grid w-full max-w-[19rem] grid-cols-[max-content_minmax(2.5rem,1fr)_max-content] items-center gap-x-2 gap-y-1 text-left text-xs tabular-nums">
          <template v-for="window in spendingWindows(row)" :key="window.key">
            <dt class="flex items-center gap-1 whitespace-nowrap text-gray-500 dark:text-dark-400">
              {{ window.label }}
              <span v-if="window.shared" class="rounded bg-gray-100 px-1 text-[10px] dark:bg-dark-700" :title="t('workspace.keySharedUsageHint')">{{ t('workspace.keySharedCap') }}</span>
            </dt>
            <dd v-if="window.limit > 0" class="contents">
              <progress
                class="spend-progress w-full"
                :class="window.tone"
                :max="window.limit"
                :value="Math.min(window.limit, Math.max(0, window.used))"
                :aria-label="[window.label, window.shared ? t('workspace.keySharedCap') : null, t('workspace.usedAndLimit')].filter(Boolean).join(' · ')"
                :aria-valuetext="window.usedText + ' / ' + window.limitText"
              />
              <span class="whitespace-nowrap text-right" :title="window.shared ? t('workspace.keySharedUsageHint') : undefined">
                <span class="font-medium" :class="window.tone === 'over-limit' ? 'text-red-700 dark:text-red-400' : ''">{{ window.usedText }}</span>
                <span class="text-gray-500 dark:text-dark-400"> / {{ window.limitText }}</span>
              </span>
            </dd>
            <dd v-else class="col-span-2 whitespace-nowrap text-right" :title="t('workspace.keyUncappedSpendingHint')">
              <span class="font-medium">{{ window.usedText }}</span>
              <span class="text-gray-500 dark:text-dark-400"> / <span :aria-label="t('workspace.keyLimitUnset')">—</span></span>
            </dd>
          </template>
        </dl>
      </template>
      <template #cell-actions="{ row }">
        <div class="flex items-center justify-end gap-1.5 whitespace-nowrap">
          <button type="button" class="btn btn-secondary px-3 py-1.5 text-xs" :disabled="!row.key" @click="useKey = row">{{ t('workspace.useKey') }}</button>
          <button type="button" class="btn btn-secondary px-3 py-1.5 text-xs" :disabled="groupsLoading" @click="editKey(row)">{{ t('common.edit') }}</button>
          <WorkspaceRowMenu>
            <button type="button" @click="policyKey = row">{{ t('workspace.keyPolicy') }}</button>
            <button type="button" :disabled="submitting" @click="openBatch([row])">{{ t('workspace.duplicateKey') }}</button>
            <button type="button" :disabled="submitting || (row.status !== 'active' && !row.group_id)" @click="toggle(row)">
              {{ t(row.status === 'active' ? 'admin.users.disable' : 'admin.users.enable') }}
            </button>
            <button type="button" class="text-red-600 dark:text-red-400" :disabled="submitting" @click="deleteKey = row">{{ t('common.delete') }}</button>
          </WorkspaceRowMenu>
        </div>
      </template>
    </DataTable>
    <Pagination v-if="total > pageSize" v-model:page="page" :total="total" :page-size="pageSize" :show-page-size-selector="false" />
  </section>

  <BaseDialog :show="editing" :title="t(current ? 'workspace.editKey' : 'workspace.createKey')" width="wide" @close="closeEditor">
    <form id="workspace-key-form" class="space-y-4" @submit.prevent="save">
      <p v-if="!current" class="rounded-lg bg-primary-50 px-3 py-2 text-sm text-primary-800 dark:bg-primary-900/20 dark:text-primary-200">{{ t('workspace.defaultKeyLimit') }}</p>
      <div class="grid gap-3 sm:grid-cols-2">
        <label class="block"><span class="input-label">{{ t('workspace.keyName') }}</span><input v-model.trim="form.name" class="input" autocomplete="off" :required="!!current" :placeholder="current ? undefined : t('workspace.autoKeyName')" /></label>
        <label class="block">
          <span class="input-label">{{ t('nav.groups') }}</span>
          <select v-model="form.groupId" class="input">
            <option :value="null">{{ t('workspace.unbound') }}</option>
            <option v-if="currentUnavailableGroup" :value="currentUnavailableGroup.id">{{ currentUnavailableGroup.name }} · {{ t('workspace.originalGroup') }}</option>
            <option v-for="group in groups" :key="group.id" :value="group.id">{{ group.name }}</option>
          </select>
        </label>
        <label v-if="!current" class="block"><span class="input-label">{{ t('workspace.customKey') }}</span><input v-model.trim="form.customKey" type="password" class="input" autocomplete="new-password" /></label>
        <label v-if="!current" class="block"><span class="input-label">{{ t('workspace.expiryDays') }}</span><input v-model.number="form.expiryDays" type="number" min="1" step="1" class="input" /></label>
        <label v-else class="block"><span class="input-label">{{ t('workspace.expiryDate') }}</span><input v-model="form.expiresAt" type="datetime-local" class="input" /></label>
        <label class="block"><span class="input-label">IP Allowlist</span><textarea v-model.trim="form.allowlist" rows="2" class="input" placeholder="192.0.2.1" /></label>
        <label class="block"><span class="input-label">IP Blocklist</span><textarea v-model.trim="form.blocklist" rows="2" class="input" placeholder="192.0.2.0/24" /></label>
      </div>
      <details :key="current?.id ?? 'new'" :open="!!current" class="rounded-lg border border-gray-200 p-3 dark:border-dark-600">
        <summary class="cursor-pointer text-sm font-semibold">{{ t('workspace.keyLimitsOptional') }} · USD</summary>
        <div class="mt-3 space-y-3">
          <p class="text-xs text-gray-500">{{ t('workspace.keyLimitsHint') }}</p>
          <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <label v-for="field in windowFields" :key="field.key" class="block">
              <span class="input-label">{{ field.label }}</span>
              <input v-model.number="form[field.key]" type="number" min="0" step="any" class="input" />
            </label>
          </div>
          <div v-if="current" class="flex flex-wrap gap-3 text-sm">
            <label class="inline-flex items-center gap-2"><input v-model="form.resetQuota" type="checkbox" />{{ t('workspace.resetLifetime') }}</label>
            <label class="inline-flex items-center gap-2"><input v-model="form.resetWindows" type="checkbox" />{{ t('workspace.resetWindows') }}</label>
          </div>
        </div>
      </details>
      <p v-if="editError" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ editError }}</p>
    </form>
    <template #footer>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn btn-secondary" :disabled="submitting" @click="closeEditor">{{ t('common.cancel') }}</button>
        <button type="submit" form="workspace-key-form" class="btn btn-primary" :disabled="submitting">{{ t('common.save') }}</button>
      </div>
    </template>
  </BaseDialog>

  <BaseDialog v-if="batch" :show="true" :title="t(batch.duplicate ? (batch.ids.length === 1 ? 'workspace.duplicateKey' : 'workspace.duplicateKeysBatch') : 'workspace.createKeysBatch')" @close="closeBatch">
    <form id="workspace-key-batch" class="space-y-4" @submit.prevent="saveBatch">
      <p v-if="batch.duplicate" class="text-sm text-gray-600 dark:text-dark-300">{{ t('workspace.duplicateKeyHelp', { count: batch.ids.length }) }}</p>
      <template v-else>
        <div class="grid gap-3 sm:grid-cols-2">
          <label class="block">
            <span class="input-label">{{ t('workspace.keyCount') }}</span>
            <input v-model.number="batch.count" class="input" type="number" min="1" :max="pageSize" step="1" required />
          </label>
          <label class="block">
            <span class="input-label">{{ t('nav.groups') }}</span>
            <select v-model="batch.groupId" class="input">
              <option :value="null">{{ t('workspace.unbound') }}</option>
              <option v-for="group in groups" :key="group.id" :value="group.id">{{ group.name }}</option>
            </select>
          </label>
        </div>
        <p class="text-sm text-gray-600 dark:text-dark-300">{{ t('workspace.batchCreateHelp') }} {{ t('workspace.defaultKeyLimit') }}</p>
      </template>
      <p v-if="batchError" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ batchError }}</p>
    </form>
    <template #footer>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn btn-secondary" :disabled="submitting" @click="closeBatch">{{ t('common.cancel') }}</button>
        <button type="submit" form="workspace-key-batch" class="btn btn-primary" :disabled="submitting">{{ t(batch.duplicate ? 'workspace.duplicateKey' : 'workspace.createKeysBatch') }}</button>
      </div>
    </template>
  </BaseDialog>

  <CustomerKeyPolicyDialog v-if="policyKey" :user-id="user.id" :key-id="policyKey.id" :key-name="policyKey.name" @close="policyKey = undefined" />
  <ConfirmDialog :show="!!deleteKey" :title="t('common.delete')" :message="t('workspace.deleteKey', { name: deleteKey?.name })" danger
    @cancel="deleteKey = undefined" @confirm="remove" />
  <UseKeyModal
    v-if="useKey"
    :show="true"
    :api-key="useKey.key"
    :base-url="baseUrl"
    :platform="useKey.group?.platform ?? groups.find(group => group.id === useKey?.group_id)?.platform ?? null"
    :claude-code-only="useKey.group?.claude_code_only"
    :allow-messages-dispatch="useKey.group?.allow_messages_dispatch"
    @close="useKey = undefined"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { managedKeysAPI, type ManagedKey, type ManagedKeyWithSpending } from '@/api/admin/managedKeys'
import type { WorkspaceMeter } from '@/api/admin/customerWorkspace'
import { useAppStore } from '@/stores/app'
import { useClipboard } from '@/composables/useClipboard'
import type { AdminUser, CreateApiKeyRequest, Group, UpdateApiKeyRequest } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import Icon from '@/components/icons/Icon.vue'
import Pagination from '@/components/common/Pagination.vue'
import UseKeyModal from '@/components/keys/UseKeyModal.vue'
import { formatDateTimeLocalInput, parseDateTimeLocalInput } from '@/utils/format'
import { extractApiErrorMessage } from '@/utils/apiError'
import CustomerKeyPolicyDialog from './CustomerKeyPolicyDialog.vue'
import WorkspaceRowMenu from './WorkspaceRowMenu.vue'
import { amount } from './workspaceFormat'

const props = defineProps<{ user: AdminUser }>()
const { t } = useI18n()
const app = useAppStore()
const { copyToClipboard } = useClipboard()
const baseUrl = computed(() => app.cachedPublicSettings?.api_base_url || window.location.origin)
const keys = ref<ManagedKeyWithSpending[]>([])
const accountSpending = ref<WorkspaceMeter>()
const groups = ref<Group[]>([])
const loading = ref(false)
const groupsLoading = ref(false)
const error = ref('')
const editError = ref('')
const revision = ref(0)
const total = ref(0)
const page = ref(1)
const pageSize = 20
const editing = ref(false)
const submitting = ref(false)
const current = ref<ManagedKey>()
const useKey = ref<ManagedKey>()
const deleteKey = ref<ManagedKey>()
const policyKey = ref<ManagedKey>()
const selectedKeys = ref<Array<string | number>>([])
const selectedRows = computed(() => keys.value.filter(key => selectedKeys.value.includes(key.id)))
const batch = ref<{ duplicate: true; ids: number[] } | { duplicate: false; count: number; groupId: number | null }>()
const batchError = ref('')
let creation = { fingerprint: '', key: '' }

const form = reactive({
  name: '', groupId: null as number | null, customKey: '', expiresAt: '', expiryDays: '' as number | string,
  allowlist: '', blocklist: '',
  quota: '' as number | string, rate_limit_5h: '' as number | string,
  rate_limit_1d: '' as number | string, rate_limit_7d: '' as number | string,
  resetQuota: false, resetWindows: false,
})
const windowFields = computed(() => [
  { key: 'rate_limit_5h', used: 'usage_5h', uncapped: 'five_hour', label: '5h', shared: { key: 'spend_5h', used: 'five_hour', label: '5h' } },
  { key: 'rate_limit_1d', used: 'usage_1d', uncapped: 'one_day', label: '1d', shared: { key: 'spend_day', used: 'today', label: t('workspace.keyToday') } },
  { key: 'rate_limit_7d', used: 'usage_7d', uncapped: 'seven_day', label: '7d', shared: null },
  { key: 'quota', used: 'quota_used', uncapped: 'total', label: t('workspace.lifetime'), shared: null },
] as const)
function spendingWindow(key: string, label: string, used: number, limit: number, shared = false) {
  return {
    key, label, used, limit, shared,
    usedText: amount(used, 4),
    limitText: limit > 0 ? amount(limit) : '',
    tone: used >= limit ? 'over-limit' : used >= limit * 0.8 ? 'near-limit' : '',
  }
}
function spendingWindows(row: ManagedKeyWithSpending) {
  const accountLimits = accountSpending.value?.scope.limits
  return windowFields.value.map(field => {
    const limit = row[field.key]
    if (limit > 0) return spendingWindow(field.key, field.label, row[field.used] ?? 0, limit)
    if (field.shared) {
      const sharedLimit = accountLimits?.[field.shared.key] ?? 0
      const sharedUsed = row.uncapped_spending[field.shared.used]
      if (sharedLimit > 0 && sharedUsed != null) {
        return spendingWindow(field.key, field.shared.label, sharedUsed, sharedLimit, true)
      }
    }
    return spendingWindow(field.key, field.label, row.uncapped_spending[field.uncapped] ?? 0, 0)
  })
}
const columns = computed(() => [
  { key: 'name', label: t('workspace.keyName') },
  { key: 'group', label: t('nav.groups') },
  { key: 'limits', label: t('workspace.keyUsageAndLimits') },
  { key: 'status', label: t('common.status') },
  { key: 'actions', label: t('common.actions'), align: 'right' as const },
])
const currentUnavailableGroup = computed(() => {
  const row = current.value
  return row?.group_id && !groups.value.some(group => group.id === row.group_id)
    ? { id: row.group_id, name: row.group?.name ?? '#' + row.group_id }
    : null
})

watch(() => [props.user.id, page.value], () => { selectedKeys.value = [] })
watch(() => [props.user.id, page.value, revision.value] as const, async ([id, nextPage], _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  loading.value = true
  error.value = ''
  try {
    const result = await managedKeysAPI.listWithSpending(id, nextPage, pageSize, controller.signal)
    if (!controller.signal.aborted) {
      keys.value = result.items
      total.value = result.total
      accountSpending.value = result.account_spending
    }
  } catch (err) {
    if (!controller.signal.aborted) error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}, { immediate: true })
watch(() => [props.user.id, revision.value] as const, async ([id], _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  groupsLoading.value = true
  try {
    const result = await managedKeysAPI.groups(id, controller.signal)
    if (!controller.signal.aborted) groups.value = result
  } catch (err) {
    if (!controller.signal.aborted) app.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    if (!controller.signal.aborted) groupsLoading.value = false
  }
}, { immediate: true })

function editKey(row?: ManagedKey) {
  current.value = row
  editError.value = ''
  creation = { fingerprint: '', key: '' }
  Object.assign(form, {
    name: row?.name ?? '', groupId: row?.group_id ?? null, customKey: '', expiryDays: '',
    expiresAt: row?.expires_at ? formatDateTimeLocalInput(Date.parse(row.expires_at) / 1000) : '',
    allowlist: row?.ip_whitelist?.join('\n') ?? '', blocklist: row?.ip_blacklist?.join('\n') ?? '',
    quota: row?.quota || '', rate_limit_5h: row?.rate_limit_5h || '', rate_limit_1d: row?.rate_limit_1d || '',
    rate_limit_7d: row?.rate_limit_7d || '', resetQuota: false, resetWindows: false,
  })
  editing.value = true
}
function closeEditor() { if (!submitting.value) editing.value = false }
function copyKeys(rows: ManagedKey[]) { void copyToClipboard(rows.map(row => row.key).join('\n')) }
function openBatch(rows?: ManagedKey[]) {
  batch.value = rows
    ? { duplicate: true, ids: rows.map(row => row.id) }
    : { duplicate: false, count: 3, groupId: null }
  batchError.value = ''
  creation = { fingerprint: '', key: '' }
}
function closeBatch() { if (!submitting.value) batch.value = undefined }
function creationKey(input: object) {
  const fingerprint = JSON.stringify(input)
  if (creation.fingerprint !== fingerprint) creation = { fingerprint, key: crypto.randomUUID() }
  return creation.key
}
async function saveBatch() {
  const draft = batch.value
  if (!draft || submitting.value) return
  submitting.value = true
  batchError.value = ''
  try {
    const input = draft.duplicate ? { source_key_ids: draft.ids } : { count: draft.count, group_id: draft.groupId }
    const result = await managedKeysAPI.createBatch(props.user.id, input, creationKey(input))
    batch.value = undefined
    selectedKeys.value = []
    page.value = 1
    revision.value++
    app.showSuccess(t('workspace.keysCreated', { count: result.count }))
  } catch (err) {
    batchError.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    submitting.value = false
  }
}
function splitIPs(value: string) { return value.split(/[\s,]+/).filter(Boolean) }
async function save() {
  if (submitting.value || (current.value && !form.name)) return
  submitting.value = true
  editError.value = ''
  try {
    const row = current.value
    const fields = {
      quota: Number(form.quota), rate_limit_5h: Number(form.rate_limit_5h), rate_limit_1d: Number(form.rate_limit_1d),
      rate_limit_7d: Number(form.rate_limit_7d), ip_whitelist: splitIPs(form.allowlist), ip_blacklist: splitIPs(form.blocklist),
    }
    if (row) {
      const expiry = form.expiresAt ? parseDateTimeLocalInput(form.expiresAt) : null
      const originalExpiry = row.expires_at ? formatDateTimeLocalInput(Date.parse(row.expires_at) / 1000) : ''
      const input: UpdateApiKeyRequest = {
        ...fields,
        name: form.name !== row.name ? form.name : undefined,
        group_id: form.groupId === row.group_id ? undefined : form.groupId ?? 0,
        expires_at: form.expiresAt === originalExpiry ? undefined : expiry === null ? '' : new Date(expiry * 1000).toISOString(),
        reset_quota: form.resetQuota,
        reset_rate_limit_usage: form.resetWindows,
      }
      await managedKeysAPI.update(props.user.id, row.id, input)
      app.showSuccess(t('workspace.saved'))
    } else {
      const input: CreateApiKeyRequest = {
        ...fields, name: form.name, group_id: form.groupId, custom_key: form.customKey || undefined,
        expires_in_days: Number(form.expiryDays) || undefined,
      }
      const idempotencyKey = creationKey(input)
      await managedKeysAPI.create(props.user.id, { ...input, name: input.name || 'API Key-' + idempotencyKey.slice(0, 8) }, idempotencyKey)
      page.value = 1
      app.showSuccess(t('workspace.keyCreated'))
    }
    editing.value = false
    revision.value++
  } catch (err) {
    editError.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    submitting.value = false
  }
}
async function toggle(row: ManagedKey) {
  if (submitting.value) return
  submitting.value = true
  try {
    await managedKeysAPI.update(props.user.id, row.id, { status: row.status === 'active' ? 'inactive' : 'active' })
    revision.value++
  } catch (err) {
    app.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    submitting.value = false
  }
}
async function remove() {
  const row = deleteKey.value
  if (!row || submitting.value) return
  deleteKey.value = undefined
  submitting.value = true
  try {
    await managedKeysAPI.remove(props.user.id, row.id)
    if (keys.value.length === 1 && page.value > 1) page.value--
    revision.value++
  } catch (err) {
    app.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    submitting.value = false
  }
}
</script>

<style scoped>
.spend-progress {
  --spend-fill: #0d9488;
  display: block;
  height: 0.375rem;
  appearance: none;
  overflow: hidden;
  border: 0;
  border-radius: 999px;
  background: rgb(148 163 184 / 0.24);
}
.spend-progress.near-limit { --spend-fill: #d97706; }
.spend-progress.over-limit { --spend-fill: #dc2626; }
.spend-progress::-webkit-progress-bar { background: transparent; }
.spend-progress::-webkit-progress-value { background: var(--spend-fill); border-radius: 999px; }
.spend-progress::-moz-progress-bar { background: var(--spend-fill); border-radius: 999px; }
</style>

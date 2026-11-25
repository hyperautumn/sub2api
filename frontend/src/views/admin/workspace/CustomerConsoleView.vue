<template>
  <AppLayout>
    <div class="space-y-5">
      <RouterLink :to="{ name: 'AdminCustomerWorkspace' }" class="text-sm font-medium text-primary-600 dark:text-primary-400">
        ← {{ t('nav.customerWorkspace') }}
      </RouterLink>
      <p v-if="loadError" role="alert" class="rounded-lg bg-red-50 p-4 text-sm text-red-700 dark:bg-red-900/20 dark:text-red-300">
        {{ loadError }} <button type="button" class="ml-2 underline" @click="loadUser">{{ t('common.refresh') }}</button>
      </p>
      <p v-if="loading && !user" class="text-sm text-gray-500">{{ t('common.loading') }}</p>
      <template v-if="user">
        <header class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0">
            <h1 class="break-words text-2xl font-semibold">{{ user.username || user.email }}</h1>
            <div class="mt-1 flex flex-wrap items-center gap-2 text-sm text-gray-500 dark:text-dark-400">
              <span class="font-mono">#{{ user.id }}</span>
              <span class="break-all">{{ user.email }}</span>
              <span class="badge" :class="user.status === 'active' ? 'badge-success' : 'badge-gray'">
                {{ t(user.status === 'active' ? 'common.active' : 'admin.users.disabled') }}
              </span>
            </div>
          </div>
        </header>
        <nav class="card flex flex-wrap gap-x-2 px-2" :aria-label="t('workspace.console')">
          <RouterLink
            v-for="tab in tabs"
            :key="tab"
            :to="{ name: 'AdminCustomerConsole', params: { id: user.id, tab } }"
            class="border-b-2 px-3 py-2.5 text-sm font-medium"
            :class="activeTab === tab ? 'border-primary-500 text-primary-700 dark:text-primary-300' : 'border-transparent text-gray-600 hover:text-gray-900 dark:text-dark-300 dark:hover:text-white'"
            :aria-current="activeTab === tab ? 'page' : undefined"
          >
            {{ t('workspace.' + tab) }}
          </RouterLink>
        </nav>

        <template v-if="activeTab === 'overview'">
          <div class="grid gap-3 sm:grid-cols-3">
            <section v-for="metric in metrics" :key="metric.label" class="card p-4">
              <h2 class="text-sm text-gray-500 dark:text-dark-400">{{ metric.label }}</h2>
              <p class="mt-2 text-xl font-semibold tabular-nums">{{ metric.value }}</p>
            </section>
          </div>
          <section class="card">
            <div class="flex flex-wrap items-center justify-between gap-2 border-b border-gray-100 px-4 py-3 dark:border-dark-700">
              <h2 class="font-semibold">{{ t('workspace.profile') }}</h2>
              <button type="button" class="btn btn-secondary" @click="dialog = 'profile'">{{ t('workspace.editProfile') }}</button>
            </div>
            <dl class="grid gap-4 p-4 sm:grid-cols-2">
              <div><dt class="text-sm text-gray-500">{{ t('admin.users.columns.role') }}</dt><dd class="mt-1">{{ t('admin.users.roles.' + user.role) }}</dd></div>
              <div><dt class="text-sm text-gray-500">{{ t('admin.users.columns.notes') }}</dt><dd class="mt-1 whitespace-pre-wrap break-words">{{ user.notes || '—' }}</dd></div>
            </dl>
            <div v-if="user.role !== 'admin'" class="flex flex-wrap justify-end gap-2 border-t border-gray-100 p-4 dark:border-dark-700">
              <button type="button" class="btn btn-secondary" :disabled="mutating" @click="toggleUser">
                {{ t(user.status === 'active' ? 'admin.users.disable' : 'admin.users.enable') }}
              </button>
              <button type="button" class="btn btn-secondary text-red-600 dark:text-red-400" :disabled="mutating" @click="dialog = 'delete'">{{ t('common.delete') }}</button>
            </div>
          </section>
        </template>

        <CustomerKeysPanel v-else-if="activeTab === 'keys'" :key="user.id" :user="user" />
        <CustomerBillingPanel v-else-if="activeTab === 'billing'" :key="user.id" :user-id="user.id" />
        <template v-else-if="activeTab === 'pricing'">
          <CustomerPolicyPanel v-if="user.role !== 'admin'" :key="user.id" :user-id="user.id" :version="version" />
          <section class="card p-4">
            <h2 class="font-semibold">{{ t('workspace.limits') }}</h2>
            <form class="mt-4 grid items-end gap-3 sm:grid-cols-[1fr_1fr_auto]" @submit.prevent="saveLimits">
              <label class="block space-y-1">
                <span class="input-label">{{ t('workspace.concurrencyCap') }}</span>
                <input v-model.number="concurrency" type="number" min="0" step="1" class="input" required />
              </label>
              <label class="block space-y-1">
                <span class="input-label">{{ t('workspace.rpmCap') }}</span>
                <input v-model.number="rpm" type="number" min="0" step="1" class="input" required />
              </label>
              <button type="submit" class="btn btn-primary" :disabled="mutating">{{ t('common.save') }}</button>
            </form>
          </section>
          <section class="card divide-y divide-gray-100 dark:divide-dark-700">
            <div class="flex flex-wrap items-center justify-between gap-3 p-4">
              <h2 class="font-semibold">{{ t('workspace.platformQuotas') }}</h2>
              <button type="button" class="btn btn-secondary" @click="dialog = 'platform'">{{ t('common.edit') }}</button>
            </div>
            <div class="flex flex-wrap items-center justify-between gap-3 p-4">
              <div>
                <h2 class="font-semibold">{{ t('workspace.groupRates') }}</h2>
                <p class="mt-1 text-sm text-gray-500">{{ t('workspace.groupRatesHint') }}</p>
              </div>
              <button type="button" class="btn btn-secondary" @click="dialog = 'groups'">{{ t('common.edit') }}</button>
            </div>
          </section>
        </template>
        <template v-else-if="activeTab === 'access'">
          <CustomerPolicyPanel v-if="user.role !== 'admin'" :key="user.id" :user-id="user.id" :version="version" access />
          <CustomerAccessPanel :key="'groups-' + user.id" :user="user" :version="version" @edit="dialog = 'groups'" />
        </template>
        <CustomerFundingPanel
          v-else-if="activeTab === 'funding'"
          :key="user.id"
          :user="user"
          :version="version"
          @deposit="dialog = 'deposit'"
          @withdraw="dialog = 'withdraw'"
        />

        <UserEditModal :show="dialog === 'profile'" :user="user" @close="closeDialog" @success="afterUpdate" />
        <UserAllowedGroupsModal :show="dialog === 'groups'" :user="user" @close="closeDialog" @success="afterUpdate" />
        <UserPlatformQuotaModal :show="dialog === 'platform'" :user="user" @close="closeDialog" @success="afterUpdate" />
        <UserBalanceModal
          :show="dialog === 'deposit' || dialog === 'withdraw'"
          :user="user"
          :operation="dialog === 'withdraw' ? 'subtract' : 'add'"
          @close="closeDialog"
          @success="afterUpdate"
        />
        <ConfirmDialog
          :show="dialog === 'delete'"
          :title="t('common.delete')"
          :message="t('workspace.deleteCustomer', { name: user.username || user.email })"
          danger
          @cancel="closeDialog"
          @confirm="removeUser"
        />
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import type { AdminUser, UpdateUserRequest } from '@/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import UserEditModal from '@/components/admin/user/UserEditModal.vue'
import UserAllowedGroupsModal from '@/components/admin/user/UserAllowedGroupsModal.vue'
import UserPlatformQuotaModal from '@/components/admin/user/UserPlatformQuotaModal.vue'
import UserBalanceModal from '@/components/admin/user/UserBalanceModal.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import CustomerPolicyPanel from './CustomerPolicyPanel.vue'
import CustomerKeysPanel from './CustomerKeysPanel.vue'
import CustomerBillingPanel from './CustomerBillingPanel.vue'
import CustomerAccessPanel from './CustomerAccessPanel.vue'
import CustomerFundingPanel from './CustomerFundingPanel.vue'
import { amount } from './workspaceFormat'

const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const app = useAppStore()
const userId = computed(() => Number(route.params.id))
const user = ref<AdminUser>()
const loading = ref(false)
const mutating = ref(false)
const loadError = ref('')
const dialog = ref<'profile' | 'groups' | 'platform' | 'deposit' | 'withdraw' | 'delete' | null>(null)
const version = ref(0)
const concurrency = ref(0)
const rpm = ref(0)
let loadVersion = 0

const allTabs = ['overview', 'keys', 'billing', 'pricing', 'access', 'funding'] as const
const tabs = computed(() => user.value?.role === 'admin' ? allTabs.filter(tab => tab !== 'keys') : allTabs)
const activeTab = computed(() => tabs.value.find(tab => tab === route.params.tab) ?? 'overview')
const metrics = computed(() => user.value ? [
  { label: t('admin.users.columns.balance'), value: amount(user.value.balance) },
  { label: t('workspace.concurrencyCap'), value: user.value.concurrency },
  { label: t('workspace.rpmCap'), value: user.value.rpm_limit ?? 0 },
] : [])

function showError(err: unknown) {
  app.showError(extractApiErrorMessage(err, t('common.error')))
}
function useUser(value: AdminUser) {
  user.value = value
  concurrency.value = value.concurrency
  rpm.value = value.rpm_limit ?? 0
}
async function loadUser() {
  const id = userId.value
  const request = ++loadVersion
  loading.value = true
  loadError.value = ''
  try {
    const value = await adminAPI.users.getById(id)
    if (request === loadVersion) useUser(value)
  } catch (err) {
    if (request === loadVersion) loadError.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (request === loadVersion) loading.value = false
  }
}
watch(userId, () => {
  user.value = undefined
  closeDialog()
  void loadUser()
}, { immediate: true })
onBeforeUnmount(() => { loadVersion++ })

function closeDialog() { dialog.value = null }
function afterUpdate() {
  closeDialog()
  version.value++
  void loadUser()
}
async function mutateUser(input: UpdateUserRequest) {
  if (!user.value || mutating.value) return
  const id = user.value.id
  mutating.value = true
  try {
    const result = await adminAPI.users.update(id, input)
    if (userId.value === id) {
      useUser(result)
      version.value++
      app.showSuccess(t('workspace.saved'))
    }
  } catch (err) {
    showError(err)
  } finally {
    mutating.value = false
  }
}
function toggleUser() {
  if (user.value?.role !== 'user') return
  void mutateUser({ status: user.value.status === 'active' ? 'disabled' : 'active' })
}
function saveLimits() {
  void mutateUser({ concurrency: concurrency.value, rpm_limit: rpm.value })
}
async function removeUser() {
  if (user.value?.role !== 'user' || mutating.value) return
  const id = user.value.id
  mutating.value = true
  closeDialog()
  try {
    await adminAPI.users.delete(id)
    if (userId.value === id) await router.replace({ name: 'AdminCustomerWorkspace' })
  } catch (err) {
    showError(err)
  } finally {
    mutating.value = false
  }
}
</script>

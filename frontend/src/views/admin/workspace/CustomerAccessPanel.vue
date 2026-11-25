<template>
  <section class="card overflow-hidden">
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 p-4 dark:border-dark-700">
      <div>
        <h2 class="font-semibold">{{ t('workspace.currentScope') }}</h2>
        <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">{{ t('workspace.accessHelp') }}</p>
      </div>
      <button type="button" class="btn btn-secondary" @click="emit('edit')">{{ t('common.edit') }}</button>
    </div>
    <p v-if="error" role="alert" class="p-4 text-sm text-red-600 dark:text-red-400">{{ error }}</p>
    <p v-else-if="loading" class="p-4 text-sm text-gray-500">{{ t('common.loading') }}</p>
    <p v-else-if="!groups.length" class="p-4 text-sm text-gray-500">{{ t('workspace.noEligibleGroups') }}</p>
    <ul v-else class="divide-y divide-gray-100 dark:divide-dark-700">
      <li v-for="group in groups" :key="group.id" class="space-y-2 p-4">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div>
            <RouterLink :to="{ name: 'AdminGroupWorkspaceDetail', params: { id: group.id } }"
              class="text-sm font-medium text-primary-600 hover:underline dark:text-primary-400">{{ group.name }}</RouterLink>
            <p class="mt-1 text-xs text-gray-500">{{ group.description || group.platform }}</p>
          </div>
          <span class="badge badge-gray tabular-nums">{{ user.group_rates?.[group.id] ?? group.rate_multiplier }}×</span>
        </div>
        <div v-if="allowlists[group.id]?.enabled && allowlists[group.id].models.length" class="flex flex-wrap gap-1.5">
          <span v-for="model in allowlists[group.id].models" :key="model" class="badge badge-gray break-all font-mono">{{ model }}</span>
        </div>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { managedKeysAPI } from '@/api/admin/managedKeys'
import type { AdminUser, Group, ModelAllowlist } from '@/types'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = defineProps<{ user: AdminUser; version: number }>()
const emit = defineEmits<{ edit: [] }>()
const { t } = useI18n()
const groups = ref<Group[]>([])
const allowlists = ref<Record<number, ModelAllowlist>>({})
const error = ref('')
const loading = ref(false)

watch(() => [props.user, props.version] as const, async ([user], _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  loading.value = true
  error.value = ''
  try {
    const catalogRequest = adminAPI.groups.getAll()
    const [catalog, result] = await Promise.all([
      catalogRequest,
      props.user.role === 'admin'
        ? catalogRequest.then(items => items.filter(group => props.user.allowed_groups?.includes(group.id)))
        : managedKeysAPI.groups(user.id, controller.signal),
    ])
    if (!controller.signal.aborted) {
      groups.value = result
      allowlists.value = Object.fromEntries(catalog.flatMap(group => group.model_allowlist ? [[group.id, group.model_allowlist]] : []))
    }
  } catch (err) {
    if (!controller.signal.aborted) error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}, { immediate: true })
</script>

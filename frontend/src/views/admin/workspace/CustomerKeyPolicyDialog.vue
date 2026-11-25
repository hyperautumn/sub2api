<template>
  <BaseDialog :show="true" :title="t('workspace.keyPolicy') + ' · ' + keyName" width="wide" @close="emit('close')">
    <p v-if="error" role="alert" class="mb-3 text-sm text-red-600 dark:text-red-400">{{ error }}</p>
    <p v-if="loading" class="text-sm text-gray-500">{{ t('common.loading') }}</p>
    <form v-else-if="loaded" id="workspace-key-policy" class="space-y-4" @submit.prevent="save">
      <p class="text-sm text-gray-500">{{ t('workspace.keyPolicyHint') }}</p>
      <div class="grid gap-3 sm:grid-cols-2">
        <label class="block">
          <span class="input-label">{{ t('workspace.limitMode') }}</span>
          <select v-model="mode" class="input">
            <option value="inherit">{{ t('workspace.inherit') }}</option>
            <option value="ratio">{{ t('workspace.ratio') }}</option>
            <option value="manual">{{ t('workspace.manual') }}</option>
          </select>
        </label>
        <label v-if="mode === 'ratio'" class="block">
          <span class="input-label">{{ t('workspace.ratio') }}</span>
          <input v-model.number="ratio" type="number" min="0.000001" max="1" step="any" class="input" required />
        </label>
      </div>
      <label class="block">
        <span class="input-label">{{ t('workspace.allowedModelIDs') }}</span>
        <textarea v-model="allowed" rows="3" class="input font-mono" :placeholder="t('workspace.inherit')" />
      </label>
      <p class="text-xs text-gray-500">{{ t('workspace.modelListHelp') }}</p>
      <template v-if="mode === 'manual'">
        <h3 class="font-semibold">{{ t('workspace.totalScope') }}</h3>
        <WorkspaceLimitFields v-model="limits" />
        <div class="flex items-end gap-2">
          <input v-model.trim="newModel" class="input min-w-0 font-mono" :aria-label="t('workspace.model')" placeholder="gpt-5.4" />
          <button type="button" class="btn btn-secondary whitespace-nowrap" :disabled="!validNewModel" @click="addModel">{{ t('workspace.addModel') }}</button>
        </div>
        <fieldset v-for="model in Object.keys(models)" :key="model" class="space-y-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700">
          <legend class="max-w-full break-all px-1 font-mono text-sm font-semibold">{{ model }}</legend>
          <WorkspaceLimitFields v-model="models[model]" />
          <button type="button" class="btn btn-secondary text-red-600 dark:text-red-400" @click="removeModel(model)">{{ t('common.remove') }}</button>
        </fieldset>
      </template>
    </form>
    <section v-if="meters.length" class="mt-4 border-t border-gray-100 pt-3 dark:border-dark-700">
      <h3 class="mb-2 font-semibold">{{ t('workspace.usedAndLimit') }}</h3>
      <WorkspaceMeters :meters="meters" />
    </section>
    <template #footer>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn btn-secondary" :disabled="saving" @click="emit('close')">{{ t('common.close') }}</button>
        <button type="submit" form="workspace-key-policy" class="btn btn-primary" :disabled="!loaded || saving">{{ t('common.save') }}</button>
      </div>
    </template>
  </BaseDialog>
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { customerWorkspaceAPI, emptyWorkspaceLimits, workspaceModelIDs, type WorkspaceKeyPolicy, type WorkspaceLimits, type WorkspaceMeter } from '@/api/admin/customerWorkspace'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import BaseDialog from '@/components/common/BaseDialog.vue'
import WorkspaceLimitFields from './WorkspaceLimitFields.vue'
import WorkspaceMeters from './WorkspaceMeters.vue'

const props = defineProps<{ userId: number; keyId: number; keyName: string }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const app = useAppStore()
const loading = ref(false)
const loaded = ref(false)
const saving = ref(false)
const error = ref('')
const revision = ref(0)
const mode = ref<WorkspaceKeyPolicy['mode']>('inherit')
const ratio = ref(1)
const limits = ref(emptyWorkspaceLimits())
const models = ref<Record<string, WorkspaceLimits>>({})
const allowed = ref('')
const newModel = ref('')
const meters = ref<WorkspaceMeter[]>([])
const validNewModel = computed(() => {
  const id = newModel.value.toLowerCase().trim()
  return /^[a-z0-9][a-z0-9._:/+@-]{0,159}$/.test(id) && !Object.prototype.hasOwnProperty.call(models.value, id)
})
function addModel() {
  if (validNewModel.value) {
    models.value[newModel.value.toLowerCase().trim()] = emptyWorkspaceLimits()
    newModel.value = ''
  }
}
function removeModel(id: string) { delete models.value[id] }
function normalized(l: WorkspaceLimits) {
  return Object.fromEntries(Object.entries(l).map(([name, value]) => [name, Number(value) || 0])) as unknown as WorkspaceLimits
}
watch(() => [props.userId, props.keyId, revision.value], async (_, __, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  loading.value = true
  error.value = ''
  try {
    const result = await customerWorkspaceAPI.keyPolicy(props.userId, props.keyId, controller.signal)
    if (controller.signal.aborted) return
    mode.value = result.policy.mode
    ratio.value = result.policy.ratio ?? 1
    allowed.value = result.policy.allowed_models?.join('\n') ?? ''
    limits.value = result.policy.limits
    models.value = result.policy.models ?? {}
    meters.value = result.meters ?? []
    loaded.value = true
  } catch (err) {
    if (!controller.signal.aborted) error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}, { immediate: true })
async function save() {
  if (saving.value || !loaded.value) return
  saving.value = true
  error.value = ''
  try {
    const input: WorkspaceKeyPolicy = {
      mode: mode.value,
      ratio: mode.value === 'ratio' ? ratio.value : undefined,
      limits: mode.value === 'manual' ? normalized(limits.value) : emptyWorkspaceLimits(),
      models: mode.value === 'manual' ? Object.fromEntries(Object.entries(models.value).map(([id, fields]) => [id, normalized(fields)])) : undefined,
      allowed_models: workspaceModelIDs(allowed.value),
    }
    await customerWorkspaceAPI.saveKeyPolicy(props.userId, props.keyId, input)
    app.showSuccess(t('workspace.saved'))
    revision.value++
  } catch (err) {
    error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    saving.value = false
  }
}
</script>

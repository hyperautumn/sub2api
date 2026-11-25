<template>
  <section class="card">
    <header class="flex flex-wrap items-center justify-between gap-2 border-b border-gray-100 p-4 dark:border-dark-700">
      <div>
        <h2 class="font-semibold">{{ t(access ? 'workspace.customerModelAccess' : 'workspace.customerPolicy') }}</h2>
        <p class="mt-1 text-sm text-gray-500">{{ t(access ? 'workspace.customerModelHint' : 'workspace.workspaceLimitsHint') }}</p>
      </div>
      <button type="button" class="btn btn-secondary" :disabled="loading || saving" @click="revision++">{{ t('common.refresh') }}</button>
    </header>
    <p v-if="error" role="alert" class="px-4 pt-4 text-sm text-red-600 dark:text-red-400">{{ error }}</p>
    <p v-if="loading" class="p-4 text-sm text-gray-500">{{ t('common.loading') }}</p>
    <form v-else-if="loaded" class="space-y-4 p-4" @submit.prevent="save">
      <template v-if="access">
        <label class="block max-w-3xl">
          <span class="input-label">{{ t('workspace.allowedModelIDs') }}</span>
          <textarea v-model="allowed" class="input font-mono" rows="4" placeholder="gpt-5.4&#10;claude-sonnet-4-6" />
        </label>
        <p class="text-xs text-gray-500">{{ t('workspace.modelListHelp') }}</p>
      </template>
      <template v-else>
        <div class="grid gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(12rem,22rem)]">
          <WorkspaceLimitFields v-model="limits" aggregate />
          <label class="block">
            <span class="input-label">{{ t('workspace.customerDiscount') }}</span>
            <input v-model.number="discount" type="number" min="0" max="1" step="0.00000001" class="input" placeholder="1.0" />
          </label>
        </div>
        <p class="text-xs text-gray-500">{{ t('workspace.discountHint') }}</p>
        <div class="space-y-3 border-t border-gray-100 pt-4 dark:border-dark-700">
          <div class="flex flex-wrap items-end justify-between gap-3">
            <div>
              <h3 class="font-semibold">{{ t('workspace.modelPolicy') }}</h3>
              <p class="mt-1 text-xs text-gray-500">{{ t('workspace.modelPolicyHint') }}</p>
            </div>
            <div class="flex max-w-full gap-2">
              <input v-model.trim="newModel" class="input min-w-0 font-mono" :aria-label="t('workspace.model')" placeholder="gpt-5.4" />
              <button type="button" class="btn btn-secondary whitespace-nowrap" :disabled="!validNewModel" @click="addModel">{{ t('workspace.addModel') }}</button>
            </div>
          </div>
          <fieldset v-for="[model, rule] in Object.entries(models)" :key="model" class="space-y-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700">
            <legend class="max-w-full break-all px-1 font-mono text-sm font-semibold">{{ model }}</legend>
            <WorkspaceLimitFields v-model="rule.limits" />
            <div class="flex flex-wrap items-end justify-between gap-2">
              <label class="block">
                <span class="input-label">{{ t('workspace.modelDiscount') }}</span>
                <input v-model.number="rule.discount" type="number" min="0" max="1" step="0.00000001" class="input" :placeholder="t('workspace.inherit')" />
              </label>
              <button type="button" class="btn btn-secondary text-red-600 dark:text-red-400" @click="delete models[model]">{{ t('common.remove') }}</button>
            </div>
          </fieldset>
        </div>
      </template>
      <div class="flex justify-end">
        <button type="submit" class="btn btn-primary" :disabled="saving">{{ t('common.save') }}</button>
      </div>
    </form>
    <div v-if="!access && meters.length" class="border-t border-gray-100 p-4 dark:border-dark-700">
      <h3 class="mb-2 font-semibold">{{ t('workspace.usedAndLimit') }}</h3>
      <WorkspaceMeters :meters="meters" />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { customerWorkspaceAPI, emptyWorkspaceLimits, workspaceModelIDs, type WorkspaceLimits, type WorkspaceMeter, type WorkspacePolicy } from '@/api/admin/customerWorkspace'
import { extractApiErrorMessage } from '@/utils/apiError'
import { useAppStore } from '@/stores/app'
import WorkspaceLimitFields from './WorkspaceLimitFields.vue'
import WorkspaceMeters from './WorkspaceMeters.vue'

const props = defineProps<{ userId: number; access?: boolean; version?: number }>()
const { t } = useI18n()
const app = useAppStore()
const limits = ref(emptyWorkspaceLimits())
const discount = ref<number | string>('')
const models = ref<Record<string, { limits: WorkspaceLimits; discount: number | string }>>({})
const allowed = ref('')
const newModel = ref('')
const meters = ref<WorkspaceMeter[]>([])
const loaded = ref(false)
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const revision = ref(0)
const validNewModel = computed(() => {
  const id = newModel.value.toLowerCase().trim()
  return /^[a-z0-9][a-z0-9._:/+@-]{0,159}$/.test(id) && !Object.prototype.hasOwnProperty.call(models.value, id)
})
function addModel() {
  if (validNewModel.value) {
    models.value[newModel.value.toLowerCase().trim()] = { limits: emptyWorkspaceLimits(), discount: '' }
    newModel.value = ''
  }
}
function numberLimits(value: WorkspaceLimits): WorkspaceLimits {
  return { rpm: +value.rpm || 0, tpm: +value.tpm || 0, concurrency: +value.concurrency || 0, spend_5h: +value.spend_5h || 0, spend_day: +value.spend_day || 0, spend_month: +value.spend_month || 0 }
}
watch(() => [props.userId, props.version, revision.value], async (_, __, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  loading.value = true
  error.value = ''
  try {
    const result = await customerWorkspaceAPI.policy(props.userId, controller.signal)
    if (controller.signal.aborted) return
    limits.value = result.policy.limits
    discount.value = result.policy.discount ?? ''
    models.value = Object.fromEntries(Object.entries(result.policy.models ?? {}).map(([id, rule]) => [id, { limits: rule.limits, discount: rule.discount ?? '' }]))
    allowed.value = result.policy.allowed_models?.join('\n') ?? ''
    meters.value = result.meters
    loaded.value = true
  } catch (err) {
    if (!controller.signal.aborted) error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}, { immediate: true })

async function save() {
  if (saving.value || !loaded.value) return
  const id = props.userId
  saving.value = true
  error.value = ''
  try {
    const policy: WorkspacePolicy = {
      limits: numberLimits(limits.value),
      discount: discount.value === '' ? undefined : Number(discount.value),
      allowed_models: workspaceModelIDs(allowed.value),
      models: Object.fromEntries(Object.entries(models.value).map(([model, rule]) => [
        model, { limits: numberLimits(rule.limits), discount: rule.discount === '' ? undefined : Number(rule.discount) },
      ])),
    }
    await customerWorkspaceAPI.savePolicy(id, policy, props.access ? 'access' : 'pricing')
    app.showSuccess(t('workspace.saved'))
    revision.value++
  } catch (err) {
    error.value = extractApiErrorMessage(err, t('common.error'))
  } finally {
    saving.value = false
  }
}
</script>

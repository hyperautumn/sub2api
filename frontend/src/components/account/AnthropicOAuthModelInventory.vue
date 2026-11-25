<template>
  <section class="space-y-2 border-t border-gray-200 pt-4 dark:border-dark-600">
    <h3 class="input-label">{{ t('admin.accounts.modelWhitelist') }}</h3>
    <p class="input-hint">{{ t('admin.accounts.anthropicOAuthInventoryHint') }}</p>
    <ModelWhitelistSelector
      :model-value="selected"
      :model-mappings="aliases"
      platform="anthropic"
      :show-sync-button="false"
      @update:model-value="updateModels"
    />
    <div v-if="aliases.length" class="text-xs text-gray-500 dark:text-gray-400">
      {{ t('admin.accounts.modelMapping') }}
      <span v-for="alias in aliases" :key="alias.from" class="ml-2">{{ alias.from }} → {{ alias.to }}</span>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { splitModelMappingObject } from '@/composables/useModelWhitelist'
import ModelWhitelistSelector from './ModelWhitelistSelector.vue'

const props = defineProps<{ modelValue?: Record<string, unknown> }>()
const emit = defineEmits<{ 'update:modelValue': [mapping: Record<string, unknown>] }>()
const { t } = useI18n()
const appStore = useAppStore()
const inventory = computed(() => splitModelMappingObject(props.modelValue))
const selected = computed(() => inventory.value.allowedModels.filter(id => !id.includes('*')))
const aliases = computed(() => inventory.value.modelMappings)

function updateModels(ids: string[]) {
  if (ids.some(id => id.includes('*'))) {
    appStore.showInfo(t('admin.accounts.targetNoWildcard'))
    return
  }
  const mapping = { ...props.modelValue }
  for (const id of selected.value) {
    if (!ids.includes(id)) delete mapping[id]
  }
  // Aliases and wildcard rules can already be present on imported accounts.
  for (const id of ids) {
    if (!Object.prototype.hasOwnProperty.call(mapping, id)) mapping[id] = id
  }
  emit('update:modelValue', mapping)
}
</script>

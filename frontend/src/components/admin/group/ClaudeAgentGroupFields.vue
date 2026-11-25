<template>
  <section class="space-y-3 border-t pt-4">
    <div class="flex items-start justify-between gap-4">
      <div>
        <h4 class="input-label">{{ t('admin.groups.claudeAgent.routing') }}</h4>
        <p class="text-xs text-gray-500">{{ simpleMode ? t('admin.groups.claudeAgent.simpleHint') : t('admin.groups.claudeAgent.hint') }}</p>
      </div>
      <Toggle v-model="enabled" :aria-label="t('admin.groups.claudeAgent.routing')" />
    </div>
    <label class="block">
      <span class="input-label">{{ t('admin.groups.claudeAgent.version') }}</span>
      <select v-model="version" class="input mt-1">
        <option value="">{{ t('admin.groups.claudeAgent.unspecified') }}</option>
        <option v-if="version && !versions.some(v => v.version === version)" :value="version">{{ version }}</option>
        <option v-for="v in versions" :key="v.version" :value="v.version">
          {{ v.version }} · {{ t('admin.groups.claudeAgent.observed', {
            last: formatTime(v.last_seen), day: v.sample_day, count: v.sample_count
          }) }}
        </option>
      </select>
    </label>
    <p v-if="failed" role="status" class="text-xs text-amber-700">{{ t('admin.groups.claudeAgent.failed') }}
      <button type="button" class="ml-1 text-primary-600" @click="load">{{ t('common.refresh') }}</button>
    </p>
    <p v-else-if="loaded && versions.length === 0" class="text-xs text-gray-500">
      {{ t('admin.groups.claudeAgent.empty') }}
    </p>
    <LocalFixture v-if="LocalFixture && groupId" :group-id="groupId" />
  </section>
</template>

<script setup lang="ts">
import { defineAsyncComponent, ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import Toggle from '@/components/common/Toggle.vue'
import { getClaudeCodeVersions, type ClaudeCodeVersionObservation } from '@/api/admin/groups'

defineProps<{ groupId?: number; simpleMode?: boolean }>()
// Production builds must not ship captured regression IDs.
const LocalFixture = import.meta.env.DEV
  ? defineAsyncComponent(() => import('./GroupClaudeLocalFixture.vue'))
  : null
const enabled = defineModel<boolean>('enabled', { required: true })
const version = defineModel<string>('version', { required: true })
const { t, locale } = useI18n()
const versions = ref<ClaudeCodeVersionObservation[]>([])
const failed = ref(false)
const loaded = ref(false)
async function load() {
  failed.value = false
  try {
    versions.value = await getClaudeCodeVersions()
    loaded.value = true
  } catch {
    failed.value = true
  }
}
onMounted(load)
function formatTime(value: string) {
  return new Intl.DateTimeFormat(locale.value, {
    dateStyle: 'short', timeStyle: 'short', timeZone: 'Asia/Singapore'
  }).format(new Date(value))
}

</script>

<template>
  <details class="text-xs text-gray-600 dark:text-gray-400">
    <summary class="cursor-pointer">{{ t('admin.groups.claudeAgent.localFixture') }}</summary>
    <div class="mt-2 flex flex-wrap items-end gap-3">
      <label>{{ t('admin.groups.claudeAgent.sample') }}
        <select v-model="fixtureName" class="input mt-1">
          <option v-for="(sample, name) in fixtures" :key="name" :value="name">{{ name }} · {{ sample.id }} / {{ sample.index }}</option>
        </select>
      </label>
      <label>cc_turn_index
        <input v-model.number="turnIndex" type="number" min="0" step="1" class="input mt-1 w-24" />
      </label>
      <span>cc_turn_origin · human</span>
      <button type="button" class="btn btn-secondary" @click="saveFixture">{{ t('admin.groups.claudeAgent.saveLocal') }}</button>
    </div>
    <p v-if="fixtureStatus" role="status" class="mt-2">{{ t('admin.groups.claudeAgent.' + fixtureStatus) }}</p>
  </details>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()
const props = defineProps<{ groupId: number }>()
// These reference pairs belong exclusively to the offline regression fixture.
const fixtures = {
  A: { id: 'e0f87403-2e36-4ffd-b8e7-810e0d352a87', index: 2 },
  B: { id: '799a2e99-2b4c-4875-b053-81cd79011152', index: 2 },
  C: { id: 'beec9ff6-b5ed-4b30-968a-8c4ce38443c6', index: 4 },
} as const
const fixtureName = ref<keyof typeof fixtures>('A')
const turnIndex = ref<number | string>(2)
const fixtureStatus = ref('')
function fixtureStorageKey(id: number) { return `sub2api:group:${id}:local-claude-fixture` }
watch(() => props.groupId, id => {
  fixtureName.value = 'A'
  turnIndex.value = 2
  fixtureStatus.value = ''
  if (!id) return
  try {
    const saved = JSON.parse(localStorage.getItem(fixtureStorageKey(id)) || 'null')
    if (!saved) return
    const match = (Object.keys(fixtures) as Array<keyof typeof fixtures>).find(name =>
      fixtures[name].id === saved.cc_prompt_id && fixtures[name].index === saved.cc_prompt_index)
    if (match && Number.isSafeInteger(saved.cc_turn_index) && saved.cc_turn_index >= 0) {
      fixtureName.value = match
      turnIndex.value = saved.cc_turn_index
    }
  } catch { /* An unavailable or invalid local fixture can be replaced. */ }
}, { immediate: true })
function saveFixture() {
  if (!props.groupId) return
  if (typeof turnIndex.value !== 'number' || !Number.isSafeInteger(turnIndex.value) || turnIndex.value < 0) {
    fixtureStatus.value = 'invalidIndex'
    return
  }
  const sample = fixtures[fixtureName.value]
  try {
    localStorage.setItem(fixtureStorageKey(props.groupId), JSON.stringify({
      cc_prompt_id: sample.id, cc_prompt_index: sample.index,
      cc_turn_index: turnIndex.value, cc_turn_origin: 'human',
    }))
    fixtureStatus.value = 'localSaved'
  } catch { fixtureStatus.value = 'localFailed' }
}
</script>

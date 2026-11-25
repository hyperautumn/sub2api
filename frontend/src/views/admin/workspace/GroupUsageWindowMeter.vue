<template>
  <div
    class="items-center gap-1.5 text-xs tabular-nums"
    :class="compact ? 'inline-flex shrink-0' : 'grid grid-cols-[auto_minmax(2rem,1fr)_auto]'"
  >
    <span
      v-if="!compact"
      class="rounded-md px-2 py-0.5 font-semibold"
      :class="window === '5h' ? 'bg-indigo-50 text-indigo-700 dark:bg-indigo-900/40 dark:text-indigo-300' : 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300'"
    >
      {{ window }}
    </span>
    <template v-if="value !== null">
      <progress
        :class="[tone, compact ? 'w-10 sm:w-14' : 'w-full']"
        :aria-label="window + ' ' + t('workspace.utilization')"
        :aria-valuetext="displayPercent"
        :value="Math.max(0, Math.min(value, 100))"
        max="100"
      />
      <strong class="min-w-9 text-right font-semibold" :class="tone">{{ displayPercent }}</strong>
    </template>
    <span v-else class="col-span-2 text-gray-500 dark:text-dark-400">{{ t('workspace.windowPending') }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ window: '5h' | '7d'; value: number | null; compact?: boolean }>()
const { t, locale } = useI18n()
const formatPercent = computed(() => new Intl.NumberFormat(locale.value, { maximumFractionDigits: 1 }))
const displayPercent = computed(() => {
  const used = Math.max(0, props.value ?? 0)
  return used > 999 ? '>999%' : formatPercent.value.format(used) + '%'
})
const tone = computed(() => (props.value ?? 0) >= 90 ? 'danger' : (props.value ?? 0) >= 75 ? 'warning' : 'normal')
</script>

<style scoped>
progress {
  --window-fill: #0f9887;
  display: block;
  height: .375rem;
  appearance: none;
  overflow: hidden;
  border: 0;
  border-radius: 999px;
  background: rgb(148 163 184 / .22);
}
progress::-webkit-progress-bar { background: transparent; }
progress::-webkit-progress-value { background: var(--window-fill); border-radius: 999px; }
progress::-moz-progress-bar { background: var(--window-fill); border-radius: 999px; }
progress.warning { --window-fill: #d97706; }
progress.danger { --window-fill: #dc2626; }
strong.warning { @apply text-amber-700 dark:text-amber-400; }
strong.danger { @apply text-red-700 dark:text-red-400; }
</style>

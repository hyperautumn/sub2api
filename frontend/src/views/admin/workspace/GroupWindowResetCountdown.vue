<template>
  <time
    v-if="countdown"
    :datetime="resetsAt"
    :title="t('workspace.resetAt') + ' ' + formatDateTime(resetsAt)"
    class="inline-flex items-center gap-1 whitespace-nowrap text-xs tabular-nums text-gray-500 dark:text-dark-400"
  >
    <Icon name="clock" size="xs" aria-hidden="true" />
    {{ countdown }}
  </time>
</template>

<script lang="ts">
import { createSharedComposable, useTimestamp } from '@vueuse/core'

const useCountdownClock = createSharedComposable(() => useTimestamp({ interval: 1000 }))
</script>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { formatDateTime } from '@/utils/format'

const props = defineProps<{ resetsAt: string; utilization: number }>()
const { t } = useI18n()
const now = useCountdownClock()
const deadline = computed(() => Date.parse(props.resetsAt))
const countdown = computed(() => {
  if (!Number.isFinite(deadline.value)) return ''
  const seconds = Math.ceil((deadline.value - now.value) / 1000)
  if (seconds <= 0) return t(props.utilization > 0 ? 'usage.resetPending' : 'usage.resetNow')

  const minutes = Math.floor(seconds / 60)
  const hours = Math.floor(minutes / 60)
  let remaining: string
  if (hours >= 24) {
    remaining = t('common.time.countdown.daysHours', { d: Math.floor(hours / 24), h: hours % 24 })
  } else if (hours > 0) {
    remaining = t('common.time.countdown.hoursMinutes', { h: hours, m: minutes % 60 })
  } else if (minutes > 0) {
    remaining = t('workspace.resetMinutesSeconds', { m: minutes, s: seconds % 60 })
  } else {
    remaining = t('workspace.resetSeconds', { s: seconds })
  }
  return t('workspace.resetRemaining', { time: remaining })
})
</script>

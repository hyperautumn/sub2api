<template>
  <div class="account-windows overflow-hidden rounded-lg border border-gray-200 bg-white dark:border-dark-600 dark:bg-dark-900">
    <div
      v-if="loading || error || !accounts.length"
      class="px-3 py-2 text-xs"
      :class="error ? 'text-red-600 dark:text-red-400' : 'text-gray-500 dark:text-dark-400'"
      :role="error ? 'alert' : 'status'"
    >
      {{ loading ? t('common.loading') : error || t('workspace.noWindowData') }}
    </div>
    <table v-else class="account-window-table w-full table-fixed text-left text-xs">
      <colgroup>
        <col class="w-[28%]" />
        <col />
        <col />
      </colgroup>
      <thead class="border-b border-gray-200 bg-gray-50 text-gray-500 dark:border-dark-700 dark:bg-dark-800 dark:text-dark-400">
        <tr>
          <th scope="col" class="font-medium">{{ t('workspace.windowAccount') }}</th>
          <th v-for="window in fields" :key="window.key" scope="col" class="font-medium">
            {{ window.label }} · {{ t('workspace.utilization') }}
          </th>
        </tr>
      </thead>
      <tbody class="divide-y divide-gray-100 dark:divide-dark-700">
        <tr v-for="account in accounts" :key="account.id">
          <th scope="row" class="account-window-identity min-w-0 font-medium">
            <span :title="account.name" class="block truncate text-gray-900 dark:text-dark-100">{{ account.name }}</span>
            <span class="mt-0.5 flex flex-wrap items-center gap-x-1.5 font-normal text-gray-500 dark:text-dark-400">
              <span :class="account.rate_limited ? 'text-amber-700 dark:text-amber-400' : account.schedulable ? 'text-emerald-700 dark:text-emerald-400' : ''">
                {{ t(account.rate_limited ? 'workspace.windowRateLimited' : account.schedulable ? 'workspace.windowSchedulable' : 'workspace.windowUnavailable') }}
              </span>
              <span>{{ account.platform }} · {{ account.type }}</span>
            </span>
          </th>
          <td v-for="window in accountFields(account)" :key="window.key" class="window-value min-w-0">
            <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5">
              <span class="window-heading hidden font-semibold text-gray-500 dark:text-dark-400">{{ window.label }}</span>
              <GroupUsageWindowMeter :window="window.label" :value="window.progress?.utilization ?? null" compact />
              <GroupWindowResetCountdown
                v-if="window.progress?.resets_at"
                :resets-at="window.progress.resets_at"
                :utilization="window.progress.utilization"
              />
            </div>
            <div
              v-if="window.stats"
              class="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] tabular-nums text-gray-500 dark:text-dark-400"
            >
              <span :title="formatCount(window.stats.requests) + ' ' + t('workspace.requests')" class="whitespace-nowrap">
                {{ formatCompactNumber(window.stats.requests) }} req
              </span>
              <span :title="formatCount(window.stats.tokens) + ' Token'" class="whitespace-nowrap">
                {{ formatCompactNumber(window.stats.tokens) }} Token
              </span>
              <span :title="t('workspace.windowAccountCost')" class="whitespace-nowrap">A {{ amount(window.stats.cost) }}</span>
              <span v-if="window.stats.user_cost != null" :title="t('workspace.windowUserCost')" class="whitespace-nowrap">
                U {{ amount(window.stats.user_cost!) }}
              </span>
            </div>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { GroupWorkspaceWindowAccount } from '@/api/admin/groups'
import { formatCompactNumber } from '@/utils/format'
import { amount } from './workspaceFormat'
import GroupUsageWindowMeter from './GroupUsageWindowMeter.vue'
import GroupWindowResetCountdown from './GroupWindowResetCountdown.vue'

defineProps<{ accounts: GroupWorkspaceWindowAccount[]; loading: boolean; error: string }>()
const { t, locale } = useI18n()
const fields = [{ key: 'five_hour', label: '5h' }, { key: 'seven_day', label: '7d' }] as const
const countFormatter = computed(() => new Intl.NumberFormat(locale.value))

function accountFields(account: GroupWorkspaceWindowAccount) {
  return fields.map(window => ({
    ...window,
    progress: account[window.key],
    stats: account[window.key]?.window_stats,
  }))
}

function formatCount(n: number) { return countFormatter.value.format(n) }
</script>

<style scoped>
.account-windows {
  container-type: inline-size;
}
.account-window-table > thead > tr > th,
.account-window-table > tbody > tr > :is(th, td) {
  padding: .375rem .625rem;
  vertical-align: top;
  font-size: .75rem;
  line-height: 1rem;
  white-space: normal;
}
@container (max-width: 30rem) {
  .account-window-table,
  .account-window-table tbody {
    display: block;
  }
  .account-window-table colgroup,
  .account-window-table thead {
    display: none;
  }
  .account-window-table tbody tr {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .account-window-table .account-window-identity {
    grid-column: 1 / -1;
    padding-bottom: 0;
  }
  .window-value + .window-value {
    border-left: 1px solid rgb(148 163 184 / .18);
  }
  .window-heading {
    display: inline;
  }
}
</style>

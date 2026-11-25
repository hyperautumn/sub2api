<template>
  <button
    type="button"
    class="btn btn-secondary px-2 py-1.5"
    :aria-label="t('common.more')"
    :title="t('common.more')"
    :popovertarget="id"
  >
    <Icon name="more" size="sm" />
  </button>
  <div
    :id="id"
    ref="panel"
    popover
    class="workspace-row-menu"
    :aria-label="t('common.more')"
    role="group"
    @click="closeAfterAction"
  >
    <slot />
  </div>
</template>

<script setup lang="ts">
import { ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'

const { t } = useI18n()
const id = useId()
const panel = ref<HTMLElement | null>(null)

function closeAfterAction(event: MouseEvent) {
  if (event.target instanceof Element && event.target.closest('button:not(:disabled), a[href]')) {
    panel.value?.hidePopover()
  }
}
</script>

<style scoped>
.workspace-row-menu {
  position: fixed;
  width: min(11rem, calc(100vw - 1.5rem));
  max-height: calc(100dvh - 1rem);
  padding: .25rem;
  border: 1px solid rgb(148 163 184 / .32);
  border-radius: .75rem;
  background: white;
  color: #334155;
  box-shadow: 0 8px 22px rgb(15 23 42 / .18);
}
.workspace-row-menu:popover-open { display: grid; gap: .125rem; }
.workspace-row-menu :deep(button) { padding: .5rem .625rem; text-align: start; border-radius: .375rem; }
.workspace-row-menu :deep(button:hover) { background: rgb(148 163 184 / .15); }
.workspace-row-menu :deep(button:disabled) { opacity: .5; }
:global(.dark) .workspace-row-menu { background: #1e293b; color: #e2e8f0; }
@supports (position-area: block-end span-inline-start) {
  .workspace-row-menu {
    inset: auto;
    margin: .25rem 0;
    position-area: block-end span-inline-start;
    position-try-fallbacks: flip-block, flip-inline;
  }
}
</style>

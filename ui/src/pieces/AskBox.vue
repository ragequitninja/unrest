<script setup lang="ts">
import { ref, useId } from 'vue'

import { useAction, type Icon } from '@/actions'
import { close, shown } from '@/dialogs'

import { useFocusTrap } from './focus'

// A question in the looks of the webGui's own confirmation box. Without confirm
// it only tells something.
const {
  title,
  icon = 'warning',
  confirm = '',
  busyLabel = '',
  disabled = false,
  action = () => {},
} = defineProps<{
  title: string
  icon?: Icon
  confirm?: string
  busyLabel?: string
  disabled?: boolean
  action?: () => unknown
}>()

const box = ref<HTMLElement | null>(null)
const id = useId()
const { busy, error, run } = useAction()

function cancel() {
  if (!busy.value) close()
}
// The action may have opened a dialog of its own to tell how it went.
const mine = shown.value
async function go() {
  if ((await run(action)) && shown.value === mine) close()
}
useFocusTrap(box, cancel)
</script>

<template>
  <div class="sweet-overlay" />
  <div ref="box" class="sweet-alert visible" role="dialog" aria-modal="true" :aria-labelledby="id" tabindex="-1">
    <div :class="`sa-icon sa-${icon}`" style="display: block" aria-hidden="true">
      <template v-if="icon === 'warning'"><span class="sa-body" /><span class="sa-dot" /></template>
      <template v-else-if="icon === 'success'"
        ><span class="sa-line sa-tip" /><span class="sa-line sa-long" />
        <div class="sa-placeholder" />
        <div class="sa-fix"
      /></template>
      <span v-else-if="icon === 'error'" class="sa-x-mark"
        ><span class="sa-line sa-left" /><span class="sa-line sa-right"
      /></span>
    </div>
    <h2 :id="id">{{ title }}</h2>
    <div class="body">
      <slot />
      <p v-if="error" class="red-text" role="alert">{{ error }}</p>
    </div>
    <div class="sa-button-container">
      <button v-if="confirm" type="button" class="cancel" :disabled="busy" @click="cancel">Cancel</button>
      <button type="button" class="confirm" :disabled="busy || disabled" @click="confirm ? go() : close()">
        {{ (busy && busyLabel) || confirm || 'OK' }}
      </button>
    </div>
  </div>
</template>

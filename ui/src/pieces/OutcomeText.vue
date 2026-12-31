<script setup lang="ts">
import type { State, Tone } from '@/text/states'

defineProps<{ state: State }>()

const colours: Record<Tone, string> = {
  on: 'green-text',
  running: 'blue-orb',
  attention: 'orange-text',
  failed: 'red-text',
  off: 'grey-text',
}
</script>

<template><span :class="colours[state[0]]">{{ state[1] }}</span></template>

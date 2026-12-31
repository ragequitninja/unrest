<script setup lang="ts">
import type { Tone } from '@/text/states'

defineProps<{ tone: Tone }>()

const orbs: Record<Tone, string> = {
  on: 'fa-circle green-orb',
  running: 'fa-refresh fa-spin blue-orb',
  attention: 'fa-circle yellow-orb',
  failed: 'fa-circle red-orb',
  off: 'fa-circle grey-orb',
}
</script>

<template><i :class="`fa orb ${orbs[tone]}`" aria-hidden="true" /></template>

<script setup lang="ts">
import type { State, Tone } from '@/text/states'

import StateOrb from './StateOrb.vue'

defineProps<{ state: State }>()

const colours: Partial<Record<Tone, string>> = { failed: 'red-text', attention: 'orange-text', running: 'blue-orb' }
</script>

<template><StateOrb :tone="state[0]" /><span :class="colours[state[0]]">{{ state[1] }}</span></template>

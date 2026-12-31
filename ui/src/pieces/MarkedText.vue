<script setup lang="ts">
import { computed } from 'vue'

import { backups, copies, copyName } from '@/store'
import { marked } from '@/text/marked'

// The daemon's sentence with the jobs it names in bold.
const { text } = defineProps<{ text: string }>()
const parts = computed(() => marked(text, [...backups.value.map((b) => b.name), ...copies.value.map(copyName)]))
</script>

<template>
  <template v-for="(p, i) in parts" :key="i"
    ><b v-if="p.bold">{{ p.text }}</b
    ><template v-else>{{ p.text }}</template></template
  >
</template>

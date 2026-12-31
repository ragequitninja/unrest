<script setup lang="ts">
import type { Destination } from '@/api/types'
import UsageBar from '@/pieces/UsageBar.vue'
import { size } from '@/text/numbers'

defineProps<{ of: Destination }>()
</script>

<template>
  <template v-if="!of.stored">{{ of.held ? '' : 'Nothing yet' }}</template>
  <UsageBar v-else-if="of.capacity" :percent="(of.stored / of.capacity) * 100" :text="size(of.stored)" />
  <template v-else>{{ size(of.stored) }}</template>
</template>

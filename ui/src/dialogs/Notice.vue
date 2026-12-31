<script setup lang="ts">
import type { Icon } from '@/actions'
import AskBox from '@/pieces/AskBox.vue'

defineProps<{ title: string; text: string; icon: Icon }>()
</script>

<template>
  <AskBox :title="title" :icon="icon"
    ><p>{{ text }}</p></AskBox
  >
</template>

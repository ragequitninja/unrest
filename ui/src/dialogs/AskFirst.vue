<script setup lang="ts">
import AskBox from '@/pieces/AskBox.vue'

defineProps<{ title: string; text: string; confirm: string; action: () => Promise<unknown> }>()
</script>

<template>
  <AskBox :title="title" :confirm="confirm" :action="action"
    ><p>{{ text }}</p></AskBox
  >
</template>

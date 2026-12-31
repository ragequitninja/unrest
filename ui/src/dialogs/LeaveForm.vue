<script setup lang="ts">
import { onUnmounted } from 'vue'

import AskBox from '@/pieces/AskBox.vue'

const { answer } = defineProps<{ answer: (go: boolean) => void; text: string }>()
onUnmounted(() => answer(false))
</script>

<template>
  <AskBox title="Leave without saving?" confirm="Leave" :action="() => answer(true)">
    <p>{{ text }}</p>
  </AskBox>
</template>

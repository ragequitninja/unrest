<script setup lang="ts">
import AskBox from '@/pieces/AskBox.vue'

defineProps<{ name: string; why: string; asks: string[]; action: () => Promise<unknown> }>()
</script>

<template>
  <AskBox :title="`Restore ${name} with these settings?`" confirm="Restore Anyway" :action="action">
    <p>{{ why }}</p>
    <ul class="asks">
      <li v-for="a in asks" :key="a">{{ a }}</li>
    </ul>
    <p>Some of this can let it reach more of this server than its own data. Go on only if you know it and what it asks for.</p>
  </AskBox>
</template>

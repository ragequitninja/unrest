<script setup lang="ts">
defineProps<{ percent: number; text: string; bar?: string }>()
</script>

<template>
  <div class="usage-disk">
    <span :style="{ width: `${Math.min(100, Math.max(0, percent))}%` }" :class="bar" /><span>{{ text }}</span>
  </div>
</template>

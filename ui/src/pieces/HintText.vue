<script setup lang="ts">
defineProps<{ text?: string; warn?: boolean }>()
</script>

<template>
  <span class="input-instructions"
    ><span :class="{ 'orange-text': warn }"><slot>{{ text }}</slot></span></span
  >
</template>

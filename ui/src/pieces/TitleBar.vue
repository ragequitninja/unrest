<script setup lang="ts">
defineProps<{ icon: string; text?: string }>()
</script>

<template>
  <div class="title">
    <span class="left inline-flex flex-row items-center gap-1">
      <i :class="`fa fa-${icon} title`" aria-hidden="true" /><h2><slot>{{ text }}</slot></h2>
    </span>
    <span class="right inline-flex flex-row items-center gap-1"><slot name="right" /></span>
  </div>
</template>

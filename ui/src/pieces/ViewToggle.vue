<script setup lang="ts">
const on = defineModel<boolean>({ required: true })
</script>

<template>
  <div class="ToggleViewMode">
    <button type="button" class="switch" role="switch" :aria-checked="on" aria-label="Advanced view" @click="on = !on">
      <span class="switch-button-label" :class="{ on }">{{ on ? 'Advanced View' : 'Basic View' }}</span>
      <span class="switch-button-background" :class="{ checked: on }"><span class="switch-button-button" /></span>
    </button>
  </div>
</template>

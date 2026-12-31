<script setup lang="ts">
defineProps<{ name: string; value: string; title: string; help?: string }>()
const picked = defineModel<string>({ required: true })
</script>

<template>
  <label class="choice">
    <input v-model="picked" type="radio" :name="name" :value="value" />
    <span
      ><b>{{ title }}</b><br /><span class="grey-text"
        ><slot>{{ help }}</slot></span
      ></span
    >
  </label>
</template>

<script setup lang="ts">
import FormRow from './FormRow.vue'

// The webGui's Apply and Done, which reads Reset while something is unsaved.
defineProps<{ dirty: boolean; busy: boolean; valid?: boolean; error?: string }>()
const emit = defineEmits<{ reset: []; done: [] }>()
</script>

<template>
  <FormRow>
    <span v-if="error" class="red-text" role="alert">{{ error }}</span>
    <span class="buttons-spaced">
      <input type="submit" value="Apply" :disabled="!dirty || !valid || busy" />
      <input
        type="button"
        :value="dirty ? 'Reset' : 'Done'"
        :disabled="busy"
        @click="dirty ? emit('reset') : emit('done')"
      />
      <slot />
    </span>
  </FormRow>
</template>

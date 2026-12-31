<script setup lang="ts">
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import PathField from '@/pieces/PathField.vue'

// The folder a restore goes into, and why it was refused.
defineProps<{ label: string; usual?: string; error: string }>()
const folder = defineModel<string>({ required: true })
defineEmits<{ enter: [] }>()
</script>

<template>
  <FormRow :label="label" plain>
    <template #default="{ label: labelledby }">
      <PathField
        v-model="folder"
        purpose="restore"
        :placeholder="usual || '/mnt/user/'"
        :labelledby="labelledby"
        @enter="$emit('enter')"
      />
      <div v-if="error" class="red-text" role="alert">{{ error }}</div>
      <HintText v-if="$slots.default"><slot /></HintText>
    </template>
  </FormRow>
</template>

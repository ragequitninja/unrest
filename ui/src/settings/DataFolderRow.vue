<script setup lang="ts">
import { computed } from 'vue'

import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import PathField from '@/pieces/PathField.vue'
import { noFolder, status } from '@/store'

const path = defineModel<string>({ required: true })
const suggested = computed(() => status.value?.data_folder.suggested || '')
const onShares = computed(() => /^\/mnt\/user0?(\/|$)/.test(path.value))
const missing = computed(
  () => status.value?.data_folder.state === 'missing' && path.value === status.value.data_folder.path && !!path.value,
)

const help =
  'Holds the history of runs, the list of what is stored at each destination, and temporary files while a backup runs. It has to be on a pool or a disk, not under /mnt/user. Losing it loses the history, never a backup. Settings and recovery keys are kept on the boot device.'
</script>

<template>
  <FormRow label="Data folder" :help="help" plain>
    <template #default="{ label }">
      <PathField v-model="path" purpose="data" :placeholder="suggested" :labelledby="label" />
      <HintText v-if="onShares" warn
        >Choose the folder on its pool or disk<template v-if="suggested">, such as {{ suggested }}</template
        >. It can't be under /mnt/user.</HintText
      >
      <HintText v-else-if="missing" warn>Its pool or disk isn't there, or can't be written to. Nothing runs until it is.</HintText>
      <HintText v-else-if="noFolder" warn
        >Choose a folder on a pool or a disk for the history of runs and temporary files. Backups can't be set up
        without one.</HintText
      >
    </template>
  </FormRow>
</template>

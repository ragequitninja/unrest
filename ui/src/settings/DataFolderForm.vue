<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import { useAction } from '@/actions'
import FormRow from '@/pieces/FormRow.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { arrayUp, noFolder, status } from '@/store'

import DataFolderRow from './DataFolderRow.vue'
import { saveDataFolder } from './save'

const stored = computed(() => status.value?.data_folder.path || status.value?.data_folder.suggested || '')
const chosen = computed(() => status.value?.data_folder.path === folder.value)
const folder = ref(stored.value)
watch(stored, (now, before) => {
  if (folder.value === before) folder.value = now
})
const { busy, error, run } = useAction()
</script>

<template>
  <form @submit.prevent="run(() => saveDataFolder(folder))">
    <TitleBar icon="database" text="Data Folder" />
    <DataFolderRow v-model="folder" />
    <FormRow v-if="noFolder || (arrayUp && !chosen) || error">
      <span v-if="error" class="red-text" role="alert">{{ error }}</span>
      <input type="submit" value="Apply" :disabled="busy || !arrayUp || chosen || !folder.trim()" />
    </FormRow>
  </form>
</template>

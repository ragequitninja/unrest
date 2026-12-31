<script setup lang="ts">
import { computed, ref } from 'vue'

import { useAction } from '@/actions'
import { api, must } from '@/api/client'
import { tidyPath } from '@/backups/job'
import { close } from '@/dialogs'
import DialogBox from '@/pieces/DialogBox.vue'
import FolderChoice from '@/restore/FolderChoice.vue'
import { began } from '@/restore/mine'
import { usualFolder, type Picked } from '@/restore/restore'
import { places } from '@/store'
import { dateOnly } from '@/text/dates'
import { list, plural } from '@/text/numbers'

const { picked, paths, names } = defineProps<{ picked: Picked; paths: string[]; names: string[] }>()
const folder = ref('')
const usual = computed(() => usualFolder(picked.source.name, places.value?.shares.map((s) => s.path) ?? []))
const to = computed(() => tidyPath(folder.value) || usual.value)
const { busy, error, run } = useAction()

const restore = () =>
  run(async () => {
    const body = {
      destination_id: picked.holder.destination_id,
      snapshot: picked.snapshot.id,
      paths,
      folder: to.value,
      existing: 'keep_both' as const,
    }
    const started = must(await api.POST('/v1/restore/files', { body }))
    close()
    await began(started)
  })
</script>

<template>
  <DialogBox title="Restore to Another Folder">
    <p>
      {{ names.length > 5 ? `The ${plural(names.length, 'item')} you ticked` : list(names) }}
      {{ names.length > 1 ? 'go' : 'goes' }} there as on {{ dateOnly(picked.snapshot.time) }}, keeping the folders
      inside.
    </p>
    <FolderChoice v-model="folder" label="Restore to" :usual="usual" :error="error" @enter="to && restore()" />
    <div class="tree-room" />
    <template #buttons>
      <button type="button" :disabled="busy || !to" @click="restore">Restore</button>
      <button type="button" @click="close">Cancel</button>
    </template>
  </DialogBox>
</template>

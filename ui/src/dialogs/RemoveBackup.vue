<script setup lang="ts">
import { ref } from 'vue'

import { api, must } from '@/api/client'
import AskBox from '@/pieces/AskBox.vue'
import ChoiceOption from '@/pieces/ChoiceOption.vue'
import { backupOf, load, settings } from '@/store'

const { id, removed } = defineProps<{ id: string; removed: () => void }>()
const stored = ref<'keep' | 'delete'>('keep')
const name = backupOf(id)?.name

async function remove() {
  const params = { path: { id }, query: { stored: stored.value } }
  must(await api.DELETE('/v1/backups/{id}', { params }))
  removed()
  await load('backups', 'copies', 'status', 'apps')
}
</script>

<template>
  <AskBox :title="`Remove ${name}?`" confirm="Remove" busy-label="Removing" :action="remove">
    <p>It stops running.</p>
    <div class="choices">
      <ChoiceOption
        v-model="stored"
        name="stored"
        value="keep"
        title="Keep what it has stored"
        help="Its dates stay under Restore, and are kept by the rule they had."
      />
      <ChoiceOption
        v-model="stored"
        name="stored"
        value="delete"
        title="Delete what it has stored"
        :help="`${settings?.tidy === 'never' ? 'Once pruning is turned on again under Settings' : 'At the next pruning'}. Files another backup job also holds stay.`"
      />
    </div>
  </AskBox>
</template>

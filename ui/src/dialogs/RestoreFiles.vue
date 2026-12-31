<script setup lang="ts">
import { ref } from 'vue'

import { api, must } from '@/api/client'
import type { Existing } from '@/api/types'
import AskBox from '@/pieces/AskBox.vue'
import ChoiceOption from '@/pieces/ChoiceOption.vue'
import { began } from '@/restore/mine'
import type { Picked } from '@/restore/restore'
import { dateOnly } from '@/text/dates'
import { plural } from '@/text/numbers'

const { picked, paths, names, changed } = defineProps<{
  picked: Picked
  paths: string[]
  names: string[]
  changed: boolean
}>()
const existing = ref<Existing>('keep_both')

async function restore() {
  const body = {
    destination_id: picked.holder.destination_id,
    snapshot: picked.snapshot.id,
    paths,
    existing: existing.value,
  }
  await began(must(await api.POST('/v1/restore/files', { body })))
}
</script>

<template>
  <AskBox
    :title="`Restore ${plural(names.length, 'item')} to ${names.length > 1 ? 'where they were' : 'where it was'}?`"
    confirm="Restore"
    :action="restore"
  >
    <p>
      As on {{ dateOnly(picked.snapshot.time) }}, from {{ picked.holder.destination_name }}.{{
        changed ? ' Some of it is there now and is different.' : ''
      }}
    </p>
    <div v-if="changed" class="choices">
      <ChoiceOption
        v-model="existing"
        name="existing"
        value="keep_both"
        title="Keep both"
        help='What is there now is renamed "... (before restore)".'
      />
      <ChoiceOption
        v-model="existing"
        name="existing"
        value="replace"
        title="Replace it"
        help="What is there now is overwritten."
      />
      <ChoiceOption
        v-model="existing"
        name="existing"
        value="skip"
        title="Skip it"
        help="Only what is missing comes back."
      />
    </div>
  </AskBox>
</template>

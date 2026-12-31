<script setup lang="ts">
import { computed, ref } from 'vue'

import { api, must } from '@/api/client'
import { useOperation } from '@/operations'
import AskBox from '@/pieces/AskBox.vue'
import ChoiceOption from '@/pieces/ChoiceOption.vue'
import { backups, copies, copyName, destinationOf, load } from '@/store'
import { list, plural, size } from '@/text/numbers'

const { id, removed } = defineProps<{ id: string; removed: () => void }>()
const d = computed(() => destinationOf(id))
const users = computed(() => backups.value.filter((b) => b.destination_id === id).map((b) => b.name))
const links = computed(() => copies.value.filter((c) => c.from_id === id || c.to_id === id).map(copyName))
const stored = ref<'keep' | 'delete'>('keep')

const kept = computed(() => {
  const x = d.value!
  const others = x.held_elsewhere ? `, ${x.held_elsewhere} of them made by other servers` : ''
  return x.held
    ? `${plural(x.held, 'backup')}, ${size(x.stored ?? 0)}${others}. You can connect to them again with their recovery key.`
    : 'You can connect to it again with its recovery key.'
})
const lost = computed(() => {
  const n = d.value!.held_elsewhere
  return n
    ? `For good, with the ${plural(n, 'backup')} other servers made.`
    : 'For good, for every backup job that used it.'
})

const { run } = useOperation(true)
async function remove() {
  const params = { path: { id }, query: { stored: stored.value } }
  await run(async () => must(await api.DELETE('/v1/destinations/{id}', { params })))
  removed()
  await load('destinations', 'backups', 'copies', 'status')
}
</script>

<template>
  <AskBox v-if="d" :title="`Remove ${d.name}?`" confirm="Remove" busy-label="Removing" :action="remove">
    <p v-if="users.length">
      {{ list(users) }} {{ users.length > 1 ? 'back' : 'backs' }} up here, and won't run until you choose another place.
    </p>
    <p v-if="links.length">
      The {{ links.length > 1 ? 'copies' : 'copy' }} {{ list(links) }} {{ links.length > 1 ? 'are' : 'is' }} removed too.
    </p>
    <div class="choices">
      <ChoiceOption v-model="stored" name="stored" value="keep" title="Leave what is stored there" :help="kept" />
      <ChoiceOption v-model="stored" name="stored" value="delete" title="Delete everything stored there" :help="lost" />
    </div>
  </AskBox>
</template>

<script setup lang="ts">
import { api, must } from '@/api/client'
import AskBox from '@/pieces/AskBox.vue'
import { copyName, copyOf, load } from '@/store'

const { id, removed } = defineProps<{ id: string; removed: () => void }>()
const copy = copyOf(id)
const name = copy ? copyName(copy) : ''

async function remove() {
  must(await api.DELETE('/v1/copies/{id}', { params: { path: { id } } }))
  removed()
  await load('copies', 'status')
}
</script>

<template>
  <AskBox :title="`Remove ${name}?`" confirm="Remove" busy-label="Removing" :action="remove">
    <p>
      It stops copying. What it already copied stays there until its rule removes it, so it can still be restored.
    </p>
  </AskBox>
</template>

<script setup lang="ts">
import { computed } from 'vue'

import { api, must } from '@/api/client'
import AskBox from '@/pieces/AskBox.vue'
import { load, queue, running } from '@/store'
import { list } from '@/text/numbers'
import { runningTitle, runTitle, stoppedApp } from '@/text/runs'

const { id } = defineProps<{ id: string }>()
const r = computed(() => (running.value?.id === id ? running.value : undefined))
const title = computed(() => {
  if (!r.value) return 'It has finished already'
  if (r.value.kind === 'restore') return 'Stop restoring?'
  const t = runningTitle(r.value)
  return `Stop ${t.charAt(0).toLowerCase()}${t.slice(1)}?`
})
const next = computed(() => (queue.value.length ? ` ${list(queue.value.map(runTitle))} won't run now either.` : ''))
const body = computed(() => {
  if (!r.value) return 'There is nothing left to stop.'
  switch (r.value.kind) {
    case 'restore':
      return `What has been put back so far stays. Nothing else is touched.${next.value}`
    case 'backup':
    case 'copy': {
      const apps = stoppedApp(r.value) ? ' What it has stopped starts again straight away.' : ''
      return `What has been sent so far stays, so the next run carries on from there.${apps}${next.value}`
    }
    default:
      return `It starts over the next time it runs.${next.value}`
  }
})

async function stop() {
  must(await api.POST('/v1/runs/{id}/stop', { params: { path: { id } } }))
  await load('runs')
}
</script>

<template>
  <AskBox v-if="r" :title="title" confirm="Stop" busy-label="Stopping" :action="stop"
    ><p>{{ body }}</p></AskBox
  >
  <AskBox v-else :title="title" icon="info"
    ><p>{{ body }}</p></AskBox
  >
</template>

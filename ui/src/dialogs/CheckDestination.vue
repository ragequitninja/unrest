<script setup lang="ts">
import { computed } from 'vue'

import { api, must } from '@/api/client'
import AskBox from '@/pieces/AskBox.vue'
import { destinationOf, load, settings } from '@/store'
import { size } from '@/text/numbers'

import { toOverview } from './go'

const { id } = defineProps<{ id: string }>()
const d = computed(() => destinationOf(id))
const percent = computed(() => settings.value?.check_percent ?? 5)

async function check() {
  must(await api.POST('/v1/destinations/{id}/check', { params: { path: { id } } }))
  await load('runs')
  toOverview()
}
</script>

<template>
  <AskBox :title="`Check ${d?.name} now?`" icon="info" confirm="Check" :action="check">
    <p>
      Reads back {{ percent === 100 ? 'all' : `${percent}%` }} of what is stored there, about
      {{ size(((d?.stored ?? 0) * percent) / 100) }}, and compares it with what was written. Backups to it wait
      meanwhile.
    </p>
  </AskBox>
</template>

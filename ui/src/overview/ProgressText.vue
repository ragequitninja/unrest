<script setup lang="ts">
import { computed } from 'vue'

import type { Run } from '@/api/types'
import UsageBar from '@/pieces/UsageBar.vue'
import { destinationOf, queue, status } from '@/store'
import { list } from '@/text/numbers'
import { runFigures, runNow, runTitle } from '@/text/runs'

const { run } = defineProps<{ run: Run }>()
const percent = computed(() => (run.progress?.permille ?? 0) / 10)

// Only what leaves this server is held to the upload limit.
const uploads = computed(
  () => (run.kind === 'backup' || run.kind === 'copy') && destinationOf(run.destination_id)?.kind !== 'disk',
)
// Speed and time left mean nothing while a run waits for something.
const figures = computed(() => runFigures(run, uploads.value ? status.value?.upload_limit : 0))
</script>

<template>
  <div class="progress">
    {{ runNow(run) }}<template v-if="run.detail"><br /><span class="orange-text">{{ run.detail }}</span></template>
    <UsageBar
      :percent="percent"
      :text="`${Math.round(percent)}%`"
      bar="greenbar"
      role="progressbar"
      aria-label="Done so far"
      :aria-valuenow="Math.round(percent)"
    />
    <span v-if="!run.detail" class="figures"
      ><b>{{ figures.strong }}</b
      >{{ figures.rest }}</span
    >
    <template v-if="queue.length"><br />Then: {{ list(queue.map(runTitle)) }}.</template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'

import { useAction } from '@/actions'
import { api, must } from '@/api/client'
import type { Run } from '@/api/types'
import { open } from '@/dialogs'
import RunDetails from '@/dialogs/RunDetails.vue'
import RunRow from '@/overview/RunRow.vue'
import ListTable from '@/pieces/ListTable.vue'
import StateText from '@/pieces/StateText.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { arrayUp, lastRun, lost, queue, running, status } from '@/store'
import { ranAt } from '@/text/dates'
import { num } from '@/text/numbers'
import { filesChanged, movedText, runDetail, runIcons, runState, runTitle, runTook } from '@/text/runs'
import { onDisk } from '@/text/states'

type Kind = 'all' | 'backups' | 'copies' | 'restores' | 'upkeep'
const PAGE = 25

const kinds: [Kind, string][] = [
  ['all', 'Everything'],
  ['backups', 'Backups'],
  ['copies', 'Copies'],
  ['restores', 'Restores'],
  ['upkeep', 'Checks and pruning'],
]
const columns = [
  { title: 'When', width: '13%' },
  { title: 'What', width: '21%' },
  { title: 'Took', width: '8%' },
  { title: 'New data', width: '8%' },
  { title: 'Files changed', width: '9%' },
  { title: 'Outcome', width: '14%' },
  { title: '', width: '27%' },
]

const kind = ref<Kind>('all')
const runs = shallowRef<Run[]>([])
const next = ref<string>()
const fetched = ref(false)
const { busy, error, run } = useAction()

const page = async (limit: number, before?: string) =>
  must(await api.GET('/v1/activity', { params: { query: { kind: kind.value, limit, before } } }))

// first loads the newest again, as many as are shown. An answer for a kind no
// longer chosen is dropped.
async function first() {
  const asked = kind.value
  await run(async () => {
    const got = await page(Math.min(100, Math.max(PAGE, runs.value.length)))
    if (asked !== kind.value) return
    runs.value = got.runs
    next.value = got.next
    fetched.value = true
  })
  if (asked !== kind.value) await first()
}
const older = () =>
  run(async () => {
    const got = await page(PAGE, next.value)
    const have = new Set(runs.value.map((r) => r.id))
    runs.value = [...runs.value, ...got.runs.filter((r) => !have.has(r.id))]
    next.value = got.next
  })

watch(
  [kind, arrayUp, lost],
  () => {
    runs.value = []
    fetched.value = false
    if (arrayUp.value && !lost.value) void first()
  },
  { immediate: true },
)
// A run that ends joins at the top; everything older stays as it is.
watch(lastRun, (r) => {
  if (!r || !fetched.value) return
  if (runs.value.some((x) => x.id === r.id)) runs.value = runs.value.map((x) => (x.id === r.id ? r : x))
  else if (r.state !== 'running' && r.state !== 'queued') void first()
})

const waiting = computed(() => new Set(queue.value.map((r) => r.id)))
// The one going has the row above, and what is over leaves the queue.
const shown = computed(() =>
  runs.value.filter((r) => r.id !== running.value?.id && r.state !== 'running' && (r.state !== 'queued' || waiting.value.has(r.id))),
)
const pool = computed(() => status.value?.data_folder.pool)
</script>

<template>
  <div v-if="!arrayUp">
    <TitleBar icon="list" text="Activity" />
    <p class="lead">
      The array is stopped. The history of runs is kept on {{ pool ? onDisk(pool) : 'one of its disks' }}, and is shown
      again when the array is started.
    </p>
  </div>
  <div v-else>
    <TitleBar icon="list" text="Activity">
      <template #right>
        <label class="aside" for="activity-kind">Show</label>
        <select id="activity-kind" v-model="kind" class="auto">
          <option v-for="[k, word] in kinds" :key="k" :value="k">{{ word }}</option>
        </select>
      </template>
    </TitleBar>
    <RunRow v-if="running" :run="running" />
    <p v-if="error" class="lead red-text" role="alert">{{ error }}</p>
    <ListTable :columns="columns" :empty="shown.length || error ? '' : fetched ? 'Nothing yet.' : 'Loading'">
      <tr
        v-for="r in shown"
        :key="r.id"
        v-memo="[r]"
        class="click"
        @click="open(RunDetails, { id: r.id })"
      >
        <td>{{ r.state === 'queued' ? 'Next' : ranAt(r.started ?? r.queued) }}</td>
        <td :title="runTitle(r)">
          <i :class="`fa fa-${runIcons[r.kind]} kind`" aria-hidden="true" /><a
            href="#"
            role="button"
            @click.prevent.stop="open(RunDetails, { id: r.id })"
            >{{ runTitle(r) }}</a
          >
        </td>
        <td>{{ runTook(r) }}</td>
        <td>{{ movedText(r) }}</td>
        <td>{{ filesChanged(r) === undefined ? '' : num(filesChanged(r)!) }}</td>
        <td><StateText :state="runState(r)" /></td>
        <td class="grey-text" :title="runDetail(r)">{{ runDetail(r) }}</td>
      </tr>
    </ListTable>
    <input v-if="next" type="button" value="Show Older" :disabled="busy" @click="older" />
  </div>
</template>

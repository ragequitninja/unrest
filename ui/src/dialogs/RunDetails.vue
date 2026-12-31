<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'

import { useAction } from '@/actions'
import { api, message, must } from '@/api/client'
import type { RunDetails } from '@/api/types'
import { close, open } from '@/dialogs'
import DialogBox from '@/pieces/DialogBox.vue'
import StateText from '@/pieces/StateText.vue'
import { backupOf, destinationOf, load, running } from '@/store'
import { clockSeconds, ranAt } from '@/text/dates'
import { num } from '@/text/numbers'
import { damagedText, filesChanged, movedText, runNote, runState, runTitle, runTook } from '@/text/runs'
import { damaged } from '@/text/states'

import RepairDestination from './RepairDestination.vue'
import RunSteps from './RunSteps.vue'

const { id } = defineProps<{ id: string }>()
const r = shallowRef<RunDetails>()
const error = ref('')

async function fetchRun() {
  try {
    r.value = must(await api.GET('/v1/activity/{id}', { params: { path: { id } } }))
  } catch (err) {
    error.value = message(err)
  }
}
onMounted(fetchRun)

const MOVED: Partial<Record<RunDetails['kind'], string>> = { copy: 'Sent', restore: 'Put back' }
const facts = computed(() => {
  const x = r.value!
  const changed = filesChanged(x)
  const rows: [string, string | undefined][] = [
    ['When', ranAt(x.started ?? x.queued)],
    ['Took', runTook(x)],
    [x.kind === 'backup' ? 'Backed up to' : '', x.kind === 'backup' ? x.destination_name : ''],
    [MOVED[x.kind] ?? 'New data', movedText(x)],
    [x.kind === 'restore' ? 'Files' : 'Files changed', changed === undefined ? '' : num(changed)],
  ]
  return rows.filter((row) => row[1])
})
const STEPS: Partial<Record<RunDetails['kind'], string>> = { backup: 'What it backed up', repair: 'What it repaired' }
const stepsTitle = computed(() => STEPS[r.value!.kind])
const note = computed(() => runNote(r.value!))
const log = computed(() => r.value!.log.map((l) => `${clockSeconds(l.at)}  ${l.text}`).join('\n'))

const job = computed(() => (r.value?.kind === 'backup' ? backupOf(r.value.job_id) : undefined))
const pattern = (path: string) => path.replace(/[\\*?[\]]/g, '\\$&')
const excluded = (path: string) => job.value?.exclude.includes(pattern(path))
const excluding = useAction()
const exclude = (path: string) =>
  excluding.run(async () => {
    const body = { exclude: [...job.value!.exclude, pattern(path)] }
    must(await api.PATCH('/v1/backups/{id}', { params: { path: { id: job.value!.id } }, body }))
    await load('backups')
  })

const leaving = useAction()
const leaveQueue = () =>
  leaving.run(async () => {
    must(await api.POST('/v1/runs/{id}/stop', { params: { path: { id } } }))
    await load('runs')
    close()
  })
const repairable = computed(() => {
  const x = r.value
  const d = destinationOf(x?.destination_id)
  const stopped = x?.kind === 'repair' && x.state === 'failed'
  return (!!x?.damaged || stopped) && !!d && damaged(d) && !running.value
})
const failure = computed(() => error.value || excluding.error.value || leaving.error.value)
</script>

<template>
  <DialogBox :title="r ? runTitle(r) : 'Details'">
    <p v-if="failure" class="red-text" role="alert">{{ failure }}</p>
    <template v-if="r">
      <dl class="facts">
        <template v-for="[k, v] in facts" :key="k"
          ><dt>{{ k }}:</dt>
          <dd>{{ v }}</dd></template
        >
        <dt>Outcome:</dt>
        <dd>
          <span><StateText :state="runState(r)" /></span>
        </dd>
        <template v-if="note"
          ><dt />
          <dd>{{ note }}</dd></template
        >
      </dl>
      <template v-if="stepsTitle && r.steps?.length">
        <div class="title">{{ stepsTitle }}</div>
        <RunSteps :steps="r.steps" ended />
      </template>
      <template v-if="r.unreadable_files.length">
        <div class="title">Couldn't be read</div>
        <table class="unraid">
          <tbody>
            <tr v-for="f in r.unreadable_files" :key="f.path">
              <td class="wrap">
                <span class="mono">{{ f.label }}</span
                ><br /><span class="grey-text">{{ f.reason }}</span>
              </td>
              <td class="end">
                <template v-if="job"
                  ><span v-if="excluded(f.path) || excluding.busy.value" class="grey-text">{{
                    excluded(f.path) ? 'Excluded' : 'Exclude'
                  }}</span
                  ><a v-else href="#" role="button" @click.prevent="exclude(f.path)">Exclude</a></template
                >
              </td>
            </tr>
          </tbody>
        </table>
      </template>
      <template v-if="r.damaged_files.length">
        <div class="title">Files that use the damaged pieces</div>
        <table class="unraid">
          <tbody>
            <tr v-for="f in r.damaged_files" :key="`${f.backup_name} ${f.label}`">
              <td class="wrap">
                <span class="mono">{{ f.label }}</span
                ><br /><span class="grey-text">{{ damagedText(f) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </template>
      <template v-if="r.log.length">
        <div class="title">Log</div>
        <pre>{{ log }}</pre>
      </template>
    </template>
    <p v-else-if="!error"><i class="fa fa-circle-o-notch fa-spin" aria-hidden="true" /> Loading</p>
    <template #buttons>
      <button v-if="repairable" type="button" @click="open(RepairDestination, { id: r!.destination_id })">Repair</button>
      <button v-if="r?.state === 'queued'" type="button" :disabled="leaving.busy.value" @click="leaveQueue">
        Don't Run It
      </button>
      <button type="button" @click="close">Close</button>
    </template>
  </DialogBox>
</template>

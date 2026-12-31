<script setup lang="ts">
import { useRouter } from 'vue-router'

import { useAct } from '@/actions'
import { api, must } from '@/api/client'
import type { Attention } from '@/api/types'
import { testSaved } from '@/destinations/testing'
import { open } from '@/dialogs'
import BackUpNow from '@/dialogs/BackUpNow.vue'
import RepairDestination from '@/dialogs/RepairDestination.vue'
import RunDetails from '@/dialogs/RunDetails.vue'
import OpsRow from '@/pieces/OpsRow.vue'
import StateOrb from '@/pieces/StateOrb.vue'
import { load, running } from '@/store'

type Action = Attention['actions'][number]

const { item } = defineProps<{ item: Attention }>()
const router = useRouter()
const { busy, act } = useAct()

const words: Record<Action, string> = {
  retry: 'Try Again',
  update_key: 'Update the Key',
  show_copy: 'Copy Details',
  show_files: 'Show the Files',
  show_run: 'Show the Log',
  open_main: 'Open Main',
  open_docker: 'Open Docker',
  open_vms: 'Open VMs',
  open_settings: 'Open Settings',
  resume: 'Resume',
  backup_now: 'Back Up Now',
  repair: 'Repair',
  look_again: 'Look Again',
}

const word = (a: Action) => {
  if (a === 'look_again' && busy.value) return 'Looking'
  return a === 'open_settings' && item.kind === 'data_folder' ? 'Choose a Folder' : words[a]
}

const id = () => item.subject.id ?? ''

async function retry() {
  if (item.subject.kind === 'copy') must(await api.POST('/v1/copies/{id}/run', { params: { path: { id: id() } } }))
  else must(await api.POST('/v1/backups/run', { body: { backup_ids: [id()], copies: true } }))
  await load('runs')
}

const run: Record<Action, () => unknown> = {
  retry,
  update_key: () => router.push({ name: 'destination', params: { id: id() } }),
  show_copy: () => router.push({ name: 'copy', params: { id: item.copy_id ?? id() } }),
  show_files: () => open(RunDetails, { id: item.run_id }),
  show_run: () => open(RunDetails, { id: item.run_id }),
  open_main: () => location.assign('/Main'),
  open_docker: () => location.assign('/Docker'),
  open_vms: () => location.assign('/VMs'),
  open_settings: () =>
    router.push({ name: 'settings', query: item.kind === 'data_folder' ? { at: 'data-folder' } : {} }),
  resume: async () => {
    must(await api.POST('/v1/settings/resume'))
    await load('status', 'backups', 'copies')
  },
  backup_now: () => open(BackUpNow),
  repair: () => open(RepairDestination, { id: id() }),
  look_again: () => testSaved(id()),
}

// What starts a run waits for the one going, as on the other tabs.
const starts: Action[] = ['retry', 'backup_now', 'repair']
const off = (a: Action) =>
  busy.value ||
  (starts.includes(a) && !!running.value) ||
  ((a === 'show_files' || a === 'show_run') && !item.run_id)
</script>

<template>
  <OpsRow>
    <template #state
      ><StateOrb :tone="item.tone" /><b>{{ item.title }}</b></template
    >
    <template v-if="item.actions.length" #buttons>
      <input
        v-for="a in item.actions"
        :key="a"
        type="button"
        :value="word(a)"
        :disabled="off(a)"
        @click="act(run[a])"
      />
    </template>
    <slot />
  </OpsRow>
</template>

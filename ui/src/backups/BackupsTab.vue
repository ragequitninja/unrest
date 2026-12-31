<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink, useRouter } from 'vue-router'

import { useAct } from '@/actions'
import type { Copy } from '@/api/types'
import ListTable from '@/pieces/ListTable.vue'
import OutcomeText from '@/pieces/OutcomeText.vue'
import StateText from '@/pieces/StateText.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import {
  arrayUp,
  cantAdd,
  noFolder,
  backupOf,
  backups,
  copies,
  copyName,
  destinations,
  destName,
  isQueued,
  paused,
  running,
} from '@/store'
import { ranAt } from '@/text/dates'
import { copyRuns, copyState, holdsText, scheduleText } from '@/text/jobs'
import { list, size } from '@/text/numbers'
import { runState } from '@/text/runs'

import { runBackup, runCopy } from './start'

const router = useRouter()
const { busy, act } = useAct()

const jobColumns = [
  { title: 'Name', width: '16%' },
  { title: 'Holds', width: '23%' },
  { title: 'Size', width: '8%' },
  { title: 'Goes to', width: '10%' },
  { title: 'Runs', width: '14%' },
  { title: 'Last run', width: '19%' },
  { title: '', width: '10%', end: true },
]
const copyColumns = [
  { title: 'Name', width: '19%' },
  { title: 'Carries', width: '28%' },
  { title: 'Runs', width: '18%' },
  { title: 'State', width: '25%' },
  { title: '', width: '10%', end: true },
]
const usable = computed(() => destinations.value.filter((d) => d.state !== 'not_confirmed').length)
const can = (id: string) => arrayUp.value && !running.value && !busy.value && !isQueued(id)
const carries = (c: Copy) =>
  c.all ? `All backups on ${destName(c.from_id)}` : list(c.carries.map((b) => backupOf(b)?.name ?? b)) || 'No backups yet'
</script>

<template>
  <div>
    <TitleBar icon="history" text="Backup Jobs" />
    <ListTable :columns="jobColumns" :empty="backups.length ? '' : 'No backup jobs yet.'">
      <tr v-for="b in backups" :key="b.id">
        <td>
          <RouterLink class="localURL" :to="{ name: 'backup', params: { id: b.id } }">{{ b.name }}</RouterLink>
        </td>
        <td :title="holdsText(b)">{{ holdsText(b) }}</td>
        <td>{{ arrayUp ? size(b.size) : '' }}</td>
        <td>
          <template v-if="b.destination_id">{{ destName(b.destination_id) }}</template>
          <span v-else class="orange-text">Nowhere yet</span>
        </td>
        <td>
          <span v-if="paused" class="orange-text">Paused</span><template v-else>{{ scheduleText(b.schedule) }}</template>
        </td>
        <td>
          <template v-if="running?.job_id === b.id">Now · <OutcomeText :state="runState(running)" /></template>
          <template v-else-if="arrayUp && b.last_run"
            >{{ ranAt(b.last_run.started ?? b.last_run.queued) }} · <OutcomeText :state="runState(b.last_run)"
          /></template>
          <span v-else-if="arrayUp" class="grey-text">Not yet</span>
        </td>
        <td class="end">
          <a
            v-if="can(b.id) && !b.not_running"
            href="#"
            role="button"
            :aria-label="`Back up ${b.name} now`"
            @click.prevent="act(() => runBackup(b.id))"
            >Back up now</a
          >
          <span v-else class="grey-text">Back up now</span>
        </td>
      </tr>
    </ListTable>
    <input
      type="button"
      value="Add Backup Job"
      :disabled="!usable || noFolder"
      :title="usable ? (noFolder ? cantAdd : undefined) : 'Add a destination first'"
      @click="router.push({ name: 'backup', params: { id: 'new' } })"
    />

    <TitleBar icon="files-o" text="Copy Jobs" />
    <ListTable :columns="copyColumns" :empty="copies.length ? '' : 'No copy jobs yet.'">
      <tr v-for="c in copies" :key="c.id">
        <td>
          <RouterLink class="localURL" :to="{ name: 'copy', params: { id: c.id } }">{{ copyName(c) }}</RouterLink>
        </td>
        <td :title="carries(c)">{{ carries(c) }}</td>
        <td>
          <span v-if="paused && c.when.mode !== 'manual'" class="orange-text">Paused</span
          ><template v-else>{{ copyRuns(c, destName) }}</template>
        </td>
        <td :title="c.problem"><StateText :state="copyState(c, destName, arrayUp)" /></td>
        <td class="end">
          <a
            v-if="can(c.id)"
            href="#"
            role="button"
            :aria-label="`Copy ${copyName(c)} now`"
            @click.prevent="act(() => runCopy(c.id))"
            >Copy now</a
          >
          <span v-else class="grey-text">Copy now</span>
        </td>
      </tr>
    </ListTable>
    <input
      type="button"
      value="Add Copy Job"
      :disabled="usable < 2 || noFolder"
      :title="usable < 2 ? 'A copy needs two destinations' : noFolder ? cantAdd : undefined"
      @click="router.push({ name: 'copy', params: { id: 'new' } })"
    />
  </div>
</template>

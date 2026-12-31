<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'

import type { Run } from '@/api/types'
import ListTable from '@/pieces/ListTable.vue'
import OutcomeText from '@/pieces/OutcomeText.vue'
import { arrayUp, backups, copies, copyName, destName, isQueued, paused, running } from '@/store'
import { ranAt } from '@/text/dates'
import { nextOfBackup, nextOfCopy } from '@/text/jobs'
import { movedText, runState, runTook } from '@/text/runs'

const columns = [
  { title: 'Job', width: '24%' },
  { title: 'Last run', width: '13%' },
  { title: 'Took', width: '8%' },
  { title: 'New data', width: '9%' },
  { title: 'Outcome', width: '16%' },
  { title: 'Next run', width: '16%' },
  { title: 'Goes to', width: '14%' },
]

interface Row {
  id: string
  route: string
  icon: string
  name: string
  last?: Run
  next: string
  to: string
}

const rows = computed<Row[]>(() => {
  const now = (id: string) => ({ paused: paused.value, arrayUp: arrayUp.value, queued: isQueued(id) })
  return [
    ...backups.value.map((b) => ({
      id: b.id,
      route: 'backup',
      icon: 'history',
      name: b.name,
      last: b.last_run,
      next: nextOfBackup(b, now(b.id)),
      to: destName(b.destination_id),
    })),
    ...copies.value.map((c) => ({
      id: c.id,
      route: 'copy',
      icon: 'files-o',
      name: copyName(c),
      last: c.last_run,
      next: nextOfCopy(c, now(c.id)),
      to: destName(c.to_id),
    })),
  ]
})
</script>

<template>
  <ListTable :columns="columns">
    <tr v-for="r in rows" :key="r.id">
      <td>
        <i :class="`fa fa-${r.icon} kind`" aria-hidden="true" /><RouterLink
          class="localURL"
          :to="{ name: r.route, params: { id: r.id } }"
          >{{ r.name }}</RouterLink
        >
      </td>
      <template v-if="running?.job_id === r.id">
        <td>Now</td>
        <td />
        <td />
        <td><OutcomeText :state="runState(running)" /></td>
      </template>
      <template v-else-if="arrayUp && r.last">
        <td>{{ ranAt(r.last.started ?? r.last.queued) }}</td>
        <td>{{ runTook(r.last) }}</td>
        <td>{{ movedText(r.last) }}</td>
        <td><OutcomeText :state="runState(r.last)" /></td>
      </template>
      <template v-else>
        <td class="grey-text">{{ arrayUp ? 'Not yet' : '' }}</td>
        <td />
        <td />
        <td />
      </template>
      <td>{{ r.next }}</td>
      <td>{{ r.to }}</td>
    </tr>
  </ListTable>
</template>

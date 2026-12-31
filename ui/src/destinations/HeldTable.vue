<script setup lang="ts">
import { computed } from 'vue'

import type { HeldBackup } from '@/api/types'
import FormRow from '@/pieces/FormRow.vue'
import ListTable from '@/pieces/ListTable.vue'
import { dayMonth } from '@/text/dates'
import { num } from '@/text/numbers'

import { heldHolds } from './words'

const { held } = defineProps<{ held: HeldBackup[] }>()
const count = computed(() => held.reduce((n, h) => n + h.count, 0))
const hosts = computed(() => [...new Set(held.map((h) => (h.this_server ? '' : h.host)))])
const columns = [
  { title: 'Backup job', width: '22%' },
  { title: 'Holds', width: '28%' },
  { title: 'Made by', width: '14%' },
  { title: 'Backups', width: '10%' },
  { title: 'First', width: '13%' },
  { title: 'Last', width: '13%' },
]
</script>

<template>
  <FormRow label="Backups found" plain>
    <span v-if="held.length"
      >{{ num(count) }}, made by
      <template v-for="(h, i) in hosts" :key="h"
        >{{ i === 0 ? '' : i === hosts.length - 1 ? ' and ' : ', ' }}<b v-if="h">{{ h }}</b
        ><template v-else>this server</template></template
      ></span
    >
    <span v-else>None yet</span>
  </FormRow>
  <ListTable v-if="held.length" :columns="columns">
    <tr v-for="h in held" :key="`${h.host} ${h.backup_id}`">
      <td>{{ h.name }}</td>
      <td :title="heldHolds(h)">{{ heldHolds(h) }}</td>
      <td>{{ h.this_server ? 'This server' : h.host }}</td>
      <td>{{ num(h.count) }}</td>
      <td>{{ dayMonth(h.first) }}</td>
      <td>{{ dayMonth(h.last) }}</td>
    </tr>
  </ListTable>
</template>

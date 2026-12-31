<script setup lang="ts">
import { RouterLink } from 'vue-router'

import type { Destination } from '@/api/types'
import ListTable from '@/pieces/ListTable.vue'
import StateText from '@/pieces/StateText.vue'
import { arrayUp, destinations } from '@/store'
import { dayAt } from '@/text/dates'
import { checkText, damaged, destState } from '@/text/states'

import StoredCell from './StoredCell.vue'
import { freeText } from './words'

const columns = [
  { title: 'Name', width: '14%' },
  { title: 'State', width: '24%' },
  { title: 'Stored', width: '13%' },
  { title: 'Free', width: '9%' },
  { title: 'Last backup', width: '14%' },
  { title: 'Last check', width: '26%' },
]
const state = (d: Destination) => destState(d, arrayUp.value)
</script>

<template>
  <ListTable :columns="columns">
    <tr v-for="d in destinations" :key="d.id">
      <td>
        <RouterLink class="localURL" :to="{ name: 'destination', params: { id: d.id } }">{{ d.name }}</RouterLink>
      </td>
      <td :title="state(d)[1]"><StateText :state="state(d)" /></td>
      <td v-if="!arrayUp" colspan="4" />
      <template v-else>
        <td><StoredCell :of="d" /></td>
        <td>{{ freeText(d) }}</td>
        <td>{{ d.last_backup ? dayAt(d.last_backup) : 'Not yet' }}</td>
        <td :title="checkText(d.last_check)">
          <span :class="{ 'red-text': damaged(d) }">{{ checkText(d.last_check) }}</span>
        </td>
      </template>
    </tr>
  </ListTable>
</template>

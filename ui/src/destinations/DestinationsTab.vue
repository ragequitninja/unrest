<script setup lang="ts">
import { RouterLink, useRouter } from 'vue-router'

import type { Destination } from '@/api/types'
import ListTable from '@/pieces/ListTable.vue'
import StateText from '@/pieces/StateText.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { arrayUp, cantAdd, backups, copies, copyName, destinations } from '@/store'
import { whereText } from '@/text/jobs'
import { list, num, plural } from '@/text/numbers'
import { destState } from '@/text/states'

import StoredCell from './StoredCell.vue'
import { freeText, kindIcons } from './words'

const router = useRouter()
const columns = [
  { title: 'Name', width: '12%' },
  { title: 'Where', width: '27%' },
  { title: 'State', width: '17%' },
  { title: 'Stored', width: '11%' },
  { title: 'Free', width: '7%' },
  { title: 'Backups held', width: '8%' },
  { title: 'Used by', width: '18%' },
]
const state = (d: Destination) => destState(d, arrayUp.value)
const users = (d: Destination) => [
  ...backups.value.filter((b) => b.destination_id === d.id).map((b) => b.name),
  ...copies.value.filter((c) => c.from_id === d.id || c.to_id === d.id).map(copyName),
]
</script>

<template>
  <div>
    <TitleBar icon="hdd-o" text="Destinations" />
    <ListTable :columns="columns" :empty="destinations.length ? '' : 'No destinations yet.'">
      <tr v-for="d in destinations" :key="d.id">
        <td>
          <i :class="`fa fa-${kindIcons[d.kind]} kind`" aria-hidden="true" /><RouterLink
            class="localURL"
            :to="{ name: 'destination', params: { id: d.id } }"
            >{{ d.name }}</RouterLink
          >
        </td>
        <td class="mono" :title="whereText(d)">{{ whereText(d) }}</td>
        <td :title="state(d)[1]"><StateText :state="state(d)" /></td>
        <td v-if="!arrayUp" colspan="3" />
        <template v-else>
          <td><StoredCell :of="d" /></td>
          <td>{{ freeText(d) }}</td>
          <td>{{ num(d.held) }}</td>
        </template>
        <td :title="list(users(d))">
          <template v-if="users(d).length">{{ users(d).length > 1 ? plural(users(d).length, 'job') : users(d)[0] }}</template>
          <span v-else class="grey-text">Nothing yet</span>
        </td>
      </tr>
    </ListTable>
    <span class="buttons-spaced">
      <input
        type="button"
        value="Add Destination"
        :disabled="!!cantAdd"
        :title="cantAdd"
        @click="router.push({ name: 'add-destination' })"
      />
      <input
        type="button"
        value="Connect to Existing Backups"
        :disabled="!!cantAdd"
        :title="cantAdd"
        @click="router.push({ name: 'connect-destination' })"
      />
    </span>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'

import { useAct } from '@/actions'
import { api, must } from '@/api/client'
import DestinationTable from '@/destinations/DestinationTable.vue'
import { open } from '@/dialogs'
import BackUpNow from '@/dialogs/BackUpNow.vue'
import MarkedText from '@/pieces/MarkedText.vue'
import OpsRow from '@/pieces/OpsRow.vue'
import OpsTable from '@/pieces/OpsTable.vue'
import StateOrb from '@/pieces/StateOrb.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { arrayUp, backups, destinations, load, lost, paused, running, status } from '@/store'
import { runsAtText } from '@/text/dates'
import { headline, needing, onDisk } from '@/text/states'

import AttentionRow from './AttentionRow.vue'
import RunsTable from './RunsTable.vue'
import RunRow from './RunRow.vue'
import SetUp from './SetUp.vue'

const { busy, act } = useAct()
const s = computed(() => status.value!)
const state = computed(() => headline(s.value))
const attention = computed(() => needing(s.value))
const ready = computed(() => backups.value.some((b) => !b.not_running))

const resume = () =>
  act(async () => {
    must(await api.POST('/v1/settings/resume'))
    await load('status', 'backups', 'copies')
  })
</script>

<template>
  <div>
    <template v-if="lost">
      <TitleBar icon="exclamation-triangle" text="Needs Attention" />
      <OpsTable>
        <AttentionRow v-for="a in attention" :key="a.id" :item="a"><MarkedText :text="a.text" /></AttentionRow>
      </OpsTable>
    </template>
    <SetUp v-else-if="!destinations.length || !backups.length" />
    <template v-else>
      <TitleBar icon="heartbeat" text="Status" />
      <RunRow v-if="running" :run="running" />
      <OpsTable v-else>
        <OpsRow>
          <template #state
            ><StateOrb :tone="state[0]" /><b>{{ state[1] }}</b></template
          >
          <template #buttons>
            <input v-if="paused" type="button" value="Resume" :disabled="busy" @click="resume" />
            <input type="button" value="Back Up Now" :disabled="!arrayUp || !ready" @click="open(BackUpNow)" />
          </template>
          <template v-if="paused">Nothing is backed up or copied on schedule until you resume.</template>
          <template v-else-if="!arrayUp"
            >Backups run when the array is started, and what was due by then runs first. The history of runs is shown
            again then too<template v-if="s.data_folder.pool"
              >: it is kept on {{ onDisk(s.data_folder.pool) }}</template
            >.</template
          >
          <template v-else-if="s.next[0]"
            >Next: <b>{{ s.next[0].name }}</b> {{ runsAtText(s.next[0].at)
            }}<template v-if="s.next[1]"
              >, then <b>{{ s.next[1].name }}</b> {{ runsAtText(s.next[1].at) }}</template
            >.</template
          >
        </OpsRow>
      </OpsTable>

      <template v-if="attention.length">
        <TitleBar icon="exclamation-triangle" text="Needs Attention" />
        <OpsTable>
          <AttentionRow v-for="a in attention" :key="a.id" :item="a"><MarkedText :text="a.text" /></AttentionRow>
        </OpsTable>
      </template>

      <TitleBar icon="calendar-check-o" text="Last and Next Runs" />
      <RunsTable />
      <TitleBar icon="hdd-o" text="Destinations" />
      <DestinationTable />
    </template>
    <a class="credit" href="https://restic.net" target="_blank" rel="noopener" title="restic, the program that makes the backups"
      ><img src="@/restic/logo.png" alt="" />Powered by <b>restic</b></a
    >
  </div>
</template>

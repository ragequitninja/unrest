<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'

import { api, message, must } from '@/api/client'
import type { RestoreSource, SourceKind } from '@/api/types'
import RunRow from '@/overview/RunRow.vue'
import FormRow from '@/pieces/FormRow.vue'
import OpsRow from '@/pieces/OpsRow.vue'
import OpsTable from '@/pieces/OpsTable.vue'
import StateOrb from '@/pieces/StateOrb.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { arrayUp, destinations, lastRun, running } from '@/store'
import { restoredText, restoredTitle, runState, runTitle } from '@/text/runs'

import AppPane from './AppPane.vue'
import FilesPane from './FilesPane.vue'
import { mine } from './mine'
import SettingsPane from './SettingsPane.vue'

const router = useRouter()
const sources = shallowRef<RestoreSource[]>()
const error = ref('')

async function fetchSources() {
  try {
    sources.value = must(await api.GET('/v1/restore/sources')).sources
    error.value = ''
  } catch (err) {
    error.value = message(err)
  }
}
// What can be restored changes with a finished backup or copy, and with which
// destinations can be reached.
watch(
  [arrayUp, () => destinations.value.map((d) => `${d.id} ${d.held} ${d.state === 'away' || d.state === 'unreachable'}`).join()],
  () => arrayUp.value && fetchSources(),
  { immediate: true },
)
watch(lastRun, (r) => {
  if (arrayUp.value && r && r.kind !== 'restore' && r.state !== 'running' && r.state !== 'queued') void fetchSources()
})

const of = (kind: SourceKind) => (sources.value ?? []).filter((s) => s.kind === kind && s.holders.length)
const folders = computed(() => of('folder'))
const containers = computed(() => of('app'))
const machines = computed(() => of('vm'))
const servers = computed(() => of('settings'))
const systems = computed(() => of('system'))
const none = computed(() => sources.value && !sources.value.some((s) => s.holders.length))

const what = ref<'files' | 'container' | 'vm' | 'server' | 'other'>('files')
const over = computed(() => {
  const r = mine.value
  return r && r.state !== 'running' ? r : undefined
})
const back = computed(() => over.value?.state === 'done' || over.value?.state === 'warnings')
</script>

<template>
  <div v-if="!arrayUp">
    <TitleBar icon="undo" text="Restore" />
    <p class="lead">The array is stopped. Start it to look through backups and restore from them.</p>
  </div>
  <div v-else-if="none">
    <TitleBar icon="undo" text="Restore" />
    <p class="lead">Nothing has been backed up yet.</p>
    <span class="buttons-spaced"
      ><input
        type="button"
        value="Connect to Existing Backups"
        @click="router.push({ name: 'connect-destination' })"
    /></span>
  </div>
  <form v-else @submit.prevent>
    <TitleBar icon="undo" text="Restore" />
    <OpsTable v-if="over">
      <OpsRow>
        <template #state
          ><StateOrb :tone="runState(over)[0]" /><b>{{
            back && over.restore ? restoredTitle(over.restore) : `${runTitle(over)}: ${runState(over)[1].toLowerCase()}`
          }}</b></template
        >
        <template v-if="over.state !== 'queued'" #buttons
          ><input type="button" value="Close" @click="mine = undefined"
        /></template>
        <template v-if="back && over.restore">{{ restoredText(over.restore) }}</template>
        {{ over.detail }}
      </OpsRow>
    </OpsTable>
    <RunRow v-if="running?.kind === 'restore'" :run="running" />
    <p v-if="error" class="lead red-text" role="alert">{{ error }}</p>
    <FormRow v-slot="{ id }" label="What to get back">
      <select :id="id" v-model="what">
        <option value="files">Files and folders</option>
        <option value="container">A Docker container</option>
        <option value="vm">A virtual machine</option>
        <option value="server">This server's settings</option>
        <option v-if="systems.length" value="other">Another system's settings</option>
      </select>
    </FormRow>
    <template v-if="sources">
      <FilesPane v-if="what === 'files'" :sources="folders" />
      <AppPane v-else-if="what === 'container'" key="container" :sources="containers" />
      <AppPane v-else-if="what === 'vm'" key="vm" :sources="machines" vm />
      <SettingsPane v-else-if="what === 'server'" key="server" :sources="servers" />
      <SettingsPane v-else key="other" :sources="systems" other />
    </template>
    <p v-else-if="!error" class="lead"><i class="fa fa-circle-o-notch fa-spin" aria-hidden="true" /> Loading</p>
  </form>
</template>

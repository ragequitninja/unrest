<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'

import { api, message, must } from '@/api/client'
import type { RestoreSource, SearchHit, SearchResult } from '@/api/types'
import { useOperation } from '@/operations'
import FormRow from '@/pieces/FormRow.vue'
import ListTable from '@/pieces/ListTable.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { useGrowing } from '@/pieces/grow'
import { status } from '@/store'
import { dateOnly } from '@/text/dates'
import { plural, size } from '@/text/numbers'

import FileBrowser from './FileBrowser.vue'
import HolderFields from './HolderFields.vue'
import { isOurs, parentOf, type Picked, type Wanted } from './restore'

const { sources } = defineProps<{ sources: RestoreSource[] }>()

const ours = computed(() => sources.filter(isOurs))
const others = computed(() => sources.filter((s) => !isOurs(s)))
const chosen = ref('')
const source = computed(() => sources.find((s) => s.source === chosen.value))
watch(
  () => sources,
  () => {
    if (!source.value) chosen.value = (ours.value[0] ?? others.value[0])?.source ?? ''
  },
  { immediate: true },
)

const picked = shallowRef<Picked>()
const wanted = shallowRef<Wanted>()
const at = ref(source.value?.name ?? '')
function choose() {
  wanted.value = undefined
  at.value = source.value!.name
}

const query = ref('')
const searched = ref('')
const hits = shallowRef<SearchHit[]>()
const error = ref('')
const { running: searching, run, cancel } = useOperation()

async function search() {
  const q = query.value.trim()
  if (!q) return
  searched.value = q
  hits.value = undefined
  error.value = ''
  try {
    const got = await run<SearchResult>(async () => must(await api.POST('/v1/restore/search', { body: { query: q } })))
    if (got) hits.value = got.hits
  } catch (err) {
    error.value = message(err)
  }
}
function closeSearch() {
  cancel()
  searched.value = ''
}
function show(h: SearchHit) {
  chosen.value = h.source
  wanted.value = { destination_id: h.destination_id, backup_id: h.backup_id, host: h.host, snapshot: h.snapshot }
  at.value = parentOf(h.path)
  closeSearch()
}
const madeBy = (h: SearchHit) => (h.host === status.value?.host ? '' : `made by ${h.host}, `)
const { shown, more, end } = useGrowing(() => hits.value ?? [])
const columns = [
  { title: 'Name', width: '34%' },
  { title: 'Folder', width: '30%' },
  { title: 'Size', width: '10%' },
  { title: 'Backed up', width: '16%' },
  { title: '', width: '10%', end: true },
]
const none = computed(() => {
  if (searching.value) return 'Looking through every backup'
  return hits.value?.length ? '' : error.value || `No file called "${searched.value}" in any backup.`
})
</script>

<template>
  <FormRow v-if="!source" plain><span>No shares or folders have been backed up yet.</span></FormRow>
  <template v-else>
    <FormRow v-slot="{ id }" label="Share">
      <select :id="id" v-model="chosen" @change="choose">
        <option v-for="s in ours" :key="s.source" :value="s.source">{{ s.label }}</option>
        <optgroup v-if="others.length" label="Made by another server">
          <option v-for="s in others" :key="s.source" :value="s.source">{{ s.label }}</option>
        </optgroup>
      </select>
    </FormRow>
    <HolderFields :key="source.source" v-model="picked" :sources="[source]" :wanted="wanted" />
    <FormRow v-slot="{ id }" label="Find a file" help="Looks in every backup that holds files.">
      <span class="inline"
        ><input
          :id="id"
          v-model="query"
          type="text"
          placeholder="Part of its name"
          autocomplete="off"
          spellcheck="false"
          @keydown.enter.prevent="search" /><input
          type="button"
          :value="searching ? 'Searching' : 'Search'"
          :disabled="searching || !query.trim()"
          @click="search"
      /></span>
    </FormRow>

    <template v-if="searched">
      <TitleBar icon="search" :text="`Files called &quot;${searched}&quot;`">
        <template #right><a href="#" role="button" @click.prevent="closeSearch">Close</a></template>
      </TitleBar>
      <ListTable :columns="columns" :empty="none">
        <tr v-for="h in shown" :key="`${h.destination_id} ${h.host} ${h.backup_id} ${h.path}`" v-memo="[h]">
          <td :title="h.name"><i class="fa fa-file-o kind" aria-hidden="true" />{{ h.name }}</td>
          <td class="mono" :title="parentOf(h.path)">{{ parentOf(h.path) }}</td>
          <td>{{ h.size === undefined ? '' : size(h.size) }}</td>
          <td :title="`${h.backup_name}, ${madeBy(h)}last ${dateOnly(h.last)}`">
            {{ plural(h.dates, 'date') }}, last {{ dateOnly(h.last) }}
          </td>
          <td class="end">
            <a href="#" role="button" :aria-label="`Show ${h.name}`" @click.prevent="show(h)">Show</a>
          </td>
        </tr>
        <tr v-if="more" ref="end">
          <td colspan="5" class="none">Loading</td>
        </tr>
      </ListTable>
    </template>
    <FileBrowser v-else-if="picked?.source === source" v-model="at" :picked="picked" />
  </template>
</template>

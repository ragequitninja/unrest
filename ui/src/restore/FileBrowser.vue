<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'

import { api, ApiError, download, message, must } from '@/api/client'
import type { SnapshotEntry } from '@/api/types'
import { notify } from '@/actions'
import { open } from '@/dialogs'
import RestoreFiles from '@/dialogs/RestoreFiles.vue'
import RestoreTo from '@/dialogs/RestoreTo.vue'
import { useGrowing } from '@/pieces/grow'
import TitleBar from '@/pieces/TitleBar.vue'
import { running } from '@/store'
import { dateOption, fileDate } from '@/text/dates'
import { plural, size } from '@/text/numbers'

import { chosenPaths, crumbs, parentOf, type Picked } from './restore'

const { picked } = defineProps<{ picked: Picked }>()
// at is the folder shown.
const at = defineModel<string>({ required: true })

const entries = shallowRef<SnapshotEntry[]>()
const error = ref('')
const ticked = ref(new Set<string>())
let asked = 0

watch(
  [() => picked.snapshot.id, () => picked.holder.destination_id, at],
  async () => {
    const mine = ++asked
    entries.value = undefined
    error.value = ''
    ticked.value = new Set()
    try {
      const query = { destination_id: picked.holder.destination_id, snapshot: picked.snapshot.id, path: at.value }
      const got = must(await api.GET('/v1/restore/browse', { params: { query } })).entries
      if (mine === asked) entries.value = got
    } catch (err) {
      if (mine !== asked) return
      if (err instanceof ApiError && err.status === 404) entries.value = []
      else error.value = message(err)
    }
  },
  { immediate: true },
)

const root = computed(() => picked.source.name)
const trail = computed(() => crumbs(root.value, at.value))
const { shown, more, end } = useGrowing(() => entries.value ?? [])

const all = computed(() => !!entries.value?.length && ticked.value.size === entries.value.length)
const tickAll = () => (ticked.value = new Set(all.value ? [] : entries.value?.map((e) => e.path)))
const tick = (path: string) => void (ticked.value.delete(path) || ticked.value.add(path))

const chosen = computed(() => (entries.value ?? []).filter((e) => ticked.value.has(e.path)))
const what = () => ({
  picked,
  paths: chosenPaths(at.value, entries.value!.length, chosen.value.map((e) => e.path)),
  names: chosen.value.map((e) => e.name),
})
const where = computed(() => (chosen.value.length > 1 ? 'Restore to Where They Were' : 'Restore to Where It Was'))

// One file comes as it is, everything else in a zip.
const zipped = computed(() => chosen.value.length > 1 || chosen.value[0]?.kind === 'folder')

function save() {
  const { paths } = what()
  const query = { destination_id: picked.holder.destination_id, snapshot: picked.snapshot.id, path: paths }
  download('/v1/restore/download', query, (why) => notify("The download couldn't be made", why, 'error'))
  const [only] = chosen.value
  const name = zipped.value ? 'A zip' : only!.name
  notify('Your download is being made', `${name} starts downloading in the browser.`, 'success')
}
</script>

<template>
  <TitleBar icon="folder-open-o">
    <span
      >{{ parentOf(root) }} /
      <template v-for="(c, i) in trail" :key="c.path"
        ><b v-if="i === trail.length - 1">{{ c.name }}</b
        ><template v-else
          ><a href="#" role="button" @click.prevent="at = c.path">{{ c.name }}</a> /
        </template></template
      ></span
    >
    <template #right
      ><span class="aside">As on {{ dateOption(picked.snapshot.time) }}</span></template
    >
  </TitleBar>
  <div class="TableContainer">
    <table class="unraid">
      <thead>
        <tr>
          <td style="width: 3%">
            <input
              type="checkbox"
              aria-label="Tick everything here"
              :checked="all"
              :disabled="!entries?.length"
              @change="tickAll"
            />
          </td>
          <td style="width: 57%">Name</td>
          <td style="width: 20%">Size</td>
          <td style="width: 20%">Last modified</td>
        </tr>
      </thead>
      <tbody>
        <tr v-if="trail.length > 1">
          <td />
          <td>
            <i class="fa fa-folder-open-o kind" aria-hidden="true" /><a
              href="#"
              role="button"
              @click.prevent="at = parentOf(at)"
              >Parent Directory</a
            >
          </td>
          <td />
          <td />
        </tr>
        <tr v-for="e in shown" :key="e.path" v-memo="[e, ticked.has(e.path)]">
          <td>
            <input type="checkbox" :aria-label="e.name" :checked="ticked.has(e.path)" @change="tick(e.path)" />
          </td>
          <td :title="e.name">
            <i :class="`fa fa-${e.kind === 'folder' ? 'folder-o' : 'file-o'} kind`" aria-hidden="true" /><a
              v-if="e.kind === 'folder'"
              href="#"
              role="button"
              @click.prevent="at = e.path"
              >{{ e.name }}</a
            ><template v-else>{{ e.name }}</template>
          </td>
          <td>
            <span v-if="e.kind === 'folder'" class="grey-text">Folder</span
            ><template v-else>{{ size(e.size ?? 0) }}</template>
          </td>
          <td>{{ e.kind === 'file' && e.modified ? fileDate(e.modified) : '' }}</td>
        </tr>
        <tr v-if="more" ref="end">
          <td colspan="4" class="none">Loading</td>
        </tr>
        <tr v-if="!entries?.length">
          <td colspan="4" class="none" :class="{ 'red-text': error }">
            {{ error || (entries ? 'Empty on this date.' : 'Loading') }}
          </td>
        </tr>
      </tbody>
    </table>
  </div>
  <div class="chosen" role="status">
    {{ chosen.length ? `${plural(chosen.length, 'item')} selected` : 'Tick the files and folders to get back' }}
  </div>
  <span class="buttons-spaced">
    <input
      type="button"
      :value="where"
      :disabled="!chosen.length || !!running || !picked.source.in_place"
      :title="picked.source.in_place ? undefined : `Made by ${picked.holder.host}, so it can only go to a folder`"
      @click="open(RestoreFiles, { ...what(), changed: chosen.some((e) => e.now === 'there') })"
    />
    <input
      type="button"
      value="Restore to Another Folder"
      :disabled="!chosen.length || !!running"
      @click="open(RestoreTo, what())"
    />
    <input type="button" value="Download" :disabled="!chosen.length" @click="save" />
    <span v-if="zipped" class="grey-text">Open the zip once to check it before you rely on it.</span>
  </span>
</template>

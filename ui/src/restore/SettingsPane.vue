<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'

import { notify, useAction } from '@/actions'
import { api, download, message, must } from '@/api/client'
import type { RestoreSource, SettingsPart } from '@/api/types'
import { tidyPath } from '@/backups/job'
import { open } from '@/dialogs'
import AskFirst from '@/dialogs/AskFirst.vue'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import ListTable from '@/pieces/ListTable.vue'
import { running } from '@/store'
import { dateOnly } from '@/text/dates'

import FolderChoice from './FolderChoice.vue'
import HolderFields from './HolderFields.vue'
import { began } from './mine'
import { isOurs, partPaths, partWords, settingsPaths, type Picked } from './restore'

// A server's settings, or with other, those of a system that isn't Unraid,
// which only a folder can take.
const { sources, other = false } = defineProps<{ sources: RestoreSource[]; other?: boolean }>()

const sorted = computed(() => [...sources].sort((a, b) => Number(isOurs(b)) - Number(isOurs(a))))
const picked = shallowRef<Picked>()
const way = ref<'zip' | 'folder' | 'place'>(other ? 'folder' : 'zip')
const inPlace = computed(() => picked.value?.source.in_place ?? false)
watch(inPlace, (can) => {
  if (picked.value && !can && way.value === 'place') way.value = 'folder'
})

const folder = ref('')
const assignments = ref(true)

const parts = shallowRef<SettingsPart[]>()
const ticked = ref<SettingsPart['part'][]>(['shares'])
const error = ref('')
let asked = 0
watch([picked, way], async () => {
  const p = picked.value
  const mine = ++asked
  parts.value = undefined
  error.value = ''
  if (!p || way.value !== 'place') return
  try {
    const query = { destination_id: p.holder.destination_id, snapshot: p.snapshot.id }
    const got = must(await api.GET('/v1/restore/settings/parts', { params: { query } })).parts
    if (mine === asked) parts.value = got
  } catch (err) {
    if (mine === asked) error.value = message(err)
  }
})
const paths = computed(() => settingsPaths(parts.value ?? [], ticked.value))
const columns = [
  { title: '', width: '3%' },
  { title: 'On the boot device', width: '42%' },
  { title: 'What it is', width: '55%' },
]

const { busy, error: refusal, run } = useAction()
const ready = computed(() => {
  if (!picked.value) return false
  if (way.value === 'zip') return true
  return !running.value && (way.value === 'folder' ? !!folder.value.trim() : !!paths.value.length)
})
async function restore(how: { folder: string } | { paths: string[] }) {
  const p = picked.value!
  const body = {
    destination_id: p.holder.destination_id,
    snapshot: p.snapshot.id,
    // Into a folder everything goes, as nothing is put in place.
    assignments: 'folder' in how || ticked.value.includes('assignments'),
    ...how,
  }
  await began(must(await api.POST('/v1/restore/settings', { body })))
}

function go() {
  const p = picked.value!
  if (way.value === 'folder') return run(() => restore({ folder: tidyPath(folder.value) }))
  if (way.value === 'place') {
    return open(AskFirst, {
      title: 'Put these files back?',
      text: `What is on the boot device now is replaced, as on ${dateOnly(p.snapshot.time)}. Most of it takes effect after a restart.`,
      confirm: 'Restore',
      action: () => restore({ paths: paths.value }),
    })
  }
  const query = {
    destination_id: p.holder.destination_id,
    snapshot: p.snapshot.id,
    assignments: assignments.value,
  }
  download('/v1/restore/settings/download', query, (why) => notify("The download couldn't be made", why, 'error'))
  notify(
    'Your download is being made',
    'A zip of the boot device starts downloading in the browser. It holds passwords and keys, so keep it somewhere safe.',
    'success',
  )
}
</script>

<template>
  <FormRow v-if="!sources.length" plain
    ><span class="orange-text">This server's settings are not in any backup.</span></FormRow
  >
  <template v-else>
    <HolderFields v-model="picked" :sources="sorted" />
    <FormRow v-if="!other" v-slot="{ id }" label="Get them back as">
      <select :id="id" v-model="way">
        <option value="zip">A new boot device (.zip)</option>
        <option value="folder">Files in a folder</option>
        <option v-if="inPlace" value="place">Chosen files, where they were</option>
      </select>
    </FormRow>
    <template v-if="way === 'zip'">
      <FormRow>
        <label class="tick"><input v-model="assignments" type="checkbox" /> Include the disk assignments</label>
        <HintText
          :warn="!assignments"
          :text="
            assignments
              ? 'Turn this off if the server has other disks now: old assignments can start the array wrongly.'
              : 'You assign every disk again before the array can start.'
          "
        />
      </FormRow>
    </template>
    <FolderChoice v-else-if="way === 'folder'" v-model="folder" label="Folder" :error="refusal" />
    <ListTable v-else :columns="columns" :empty="parts?.length ? '' : error || (parts ? 'Nothing here.' : 'Loading')">
      <tr v-for="p in parts" :key="p.part">
        <td><input v-model="ticked" type="checkbox" :value="p.part" :aria-label="partWords[p.part]" /></td>
        <td class="mono" :title="partPaths(p.paths)">{{ partPaths(p.paths) }}</td>
        <td>
          {{ partWords[p.part]
          }}<span v-if="p.part === 'assignments'" class="orange-text">
            · Old assignments can start the array wrongly. Leave it out unless the disks are the same.</span
          >
        </td>
      </tr>
    </ListTable>
    <FormRow v-if="other"
      ><span
        >They belong to a different system, so they can be looked at in a folder but not put in place here.</span
      ></FormRow
    >
    <FormRow>
      <input
        type="button"
        :value="way === 'zip' ? 'Download' : 'Restore'"
        :disabled="busy || !ready"
        @click="go"
      />
    </FormRow>
  </template>
</template>

<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'

import { useAction } from '@/actions'
import { api, ApiError, must } from '@/api/client'
import type { RestoreSource } from '@/api/types'
import { appSize, tidyPath } from '@/backups/job'
import { open } from '@/dialogs'
import AcceptApp from '@/dialogs/AcceptApp.vue'
import AskFirst from '@/dialogs/AskFirst.vue'
import AppTile from '@/pieces/AppTile.vue'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import ListTable from '@/pieces/ListTable.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { appOf, apps, docker, isStack, isVm, running, stackText, vms } from '@/store'
import { dateOnly } from '@/text/dates'
import { list, size } from '@/text/numbers'

import FolderChoice from './FolderChoice.vue'
import HolderFields from './HolderFields.vue'
import { began } from './mine'
import { ownFolders, type Picked, stackAside } from './restore'

const { sources, vm } = defineProps<{ sources: RestoreSource[]; vm?: boolean }>()
const host = computed(() => (vm ? vms.value : docker.value))

const columns = [
  { title: '', width: '3%' },
  { title: 'Name', width: '27%' },
  { title: 'Kept in', width: '45%' },
  { title: 'Size', width: '25%' },
]
// Every one that is here, and those only backups still hold.
const rows = computed(() => {
  const held = new Map(sources.map((s) => [s.name, s]))
  const here = apps.value.filter((a) => a.installed && isVm(a.id) === !!vm && !held.has(a.id))
  return [
    ...sources.map((s) => ({ id: s.name, name: s.label, source: s, bytes: s.size ?? appSize(appOf(s.name)).size })),
    ...here.map((a) => ({ id: a.id, name: a.name, source: undefined, bytes: appSize(a).size })),
  ].sort((a, b) => a.name.localeCompare(b.name))
})
const keptIn = (s: RestoreSource) =>
  list([...new Set(s.holders.map((h) => (h.this_server ? h.backup_name : `${h.backup_name}, made by ${h.host}`)))])

const one = ref('')
const source = computed(() => sources.find((s) => s.name === one.value))
const picked = shallowRef<Picked>()
const date = computed(() => (picked.value ? dateOnly(picked.value.snapshot.time) : 'the date you choose'))
const app = computed(() => appOf(one.value))
const aside = computed(() => ownFolders(app.value))
const folder = ref('')
// What another server's app wants of this one may be too much, and its files are
// worth having without it.
const foreign = computed(() => !!picked.value && !picked.value.holder.this_server)
const way = ref<'docker' | 'folder'>('docker')
const again = computed(() => source.value!.in_place && !(foreign.value && way.value === 'folder'))

const restore = (to?: string, accept = false) => async () => {
  const p = picked.value!
  const body = {
    destination_id: p.holder.destination_id,
    snapshot: p.snapshot.id,
    app: p.source.name,
    accept,
    ...(to ? { folder: to } : {}),
  }
  try {
    await began(must(await api.POST('/v1/restore/app', { body })))
  } catch (err) {
    const why = err instanceof ApiError ? err.problem : undefined
    if (why?.type !== 'problem:needs-consent') throw err
    open(AcceptApp, {
      name: p.source.label,
      why: why.detail,
      asks: why.asks ?? [],
      action: restore(to, true),
    })
  }
}
const { busy, error: refusal, run } = useAction()
const ask = () =>
  open(AskFirst, {
    title: `Restore ${source.value!.label}?`,
    text: `It comes back as it was on ${date.value}. What it has now is moved aside, not deleted.`,
    confirm: 'Restore',
    action: restore(),
  })
</script>

<template>
  <ListTable :columns="columns" :empty="rows.length ? '' : vm ? 'No virtual machines.' : 'No containers.'">
    <tr v-for="r in rows" :key="r.id">
      <td>
        <input v-model="one" type="radio" name="one" :value="r.id" :disabled="!r.source" :aria-label="r.name" />
      </td>
      <td>
        <AppTile :id="r.id" :name="r.name" />{{ r.name
        }}<span v-if="stackText(r.id)" class="grey-text">{{ ' ' }}{{ stackText(r.id) }}</span>
      </td>
      <td>
        <template v-if="r.source">{{ keptIn(r.source) }}</template>
        <span v-else class="orange-text">Not in any backup</span>
      </td>
      <td>{{ r.bytes ? size(r.bytes) : '' }}</td>
    </tr>
  </ListTable>
  <template v-if="source">
    <TitleBar :icon="vm ? 'desktop' : 'cube'" :text="`Restore ${source.label}`" />
    <HolderFields :key="source.source" v-model="picked" :sources="[source]" />
    <FormRow v-if="source.in_place && foreign" v-slot="{ id }" label="Get it back as">
      <select :id="id" v-model="way">
        <option value="docker">{{
          isStack(source.name) ? 'A stack on this server' : `${vm ? 'A virtual machine' : 'A container'} that runs here`
        }}</option>
        <option value="folder">Files in a folder</option>
      </select>
    </FormRow>
    <template v-if="again">
      <FormRow label="What happens" plain>
        <ol v-if="isStack(source.name)" class="steps">
          <li>The containers of {{ source.label }} are stopped.</li>
          <li v-if="stackAside(app)">
            {{ stackAside(app) > 1 ? 'Its folders are' : 'Its folder is' }} renamed to end in
            <span class="mono">.before-restore</span>, since what it saved after {{ date }} isn't in the backup.
          </li>
          <li>Its compose files and its data are put back as they were on {{ date }}.</li>
          <li>
            Its containers are started again, if they were running. If the stack is no longer on this server, choose
            Compose Up on the Docker page.
          </li>
        </ol>
        <ol v-else class="steps">
          <li>{{ source.label }} is {{ vm ? 'shut down' : 'stopped' }}.</li>
          <li v-if="aside.length">
            Its {{ vm ? 'disk' : 'folder' }}{{ aside.length > 1 ? 's are' : ' is' }} renamed to
            <template v-for="(p, i) in aside" :key="p"
              >{{ i === 0 ? '' : i === aside.length - 1 ? ' and ' : ', '
              }}<span class="mono">{{ p }}.before-restore</span></template
            >, since what it saved after {{ date }} isn't in the backup.
          </li>
          <li v-if="vm">Its disks and its settings are put back as they were on {{ date }}.</li>
          <li v-else>
            Its template and its data are put back as they were on {{ date }}, and the container is made again from the
            template.
          </li>
          <li v-if="vm">It is started, if it ran before this or when it was backed up.</li>
          <li v-else>It is started again, if it was running when it was backed up.</li>
        </ol>
      </FormRow>
      <FormRow>
        <HintText
          v-if="host.state !== 'on'"
          warn
          :text="`${vm ? 'The VM manager' : 'Docker'} isn't running. Start it under Settings first.`"
        />
        <input
          type="button"
          value="Restore"
          :disabled="!picked || !!running || host.state !== 'on'"
          @click="ask"
        />
      </FormRow>
    </template>
    <template v-else>
      <FolderChoice v-model="folder" label="Folder" :error="refusal">
        <template v-if="!source.in_place" #default
          >Its backup can't set it up again here, so its files are put in a folder.</template
        >
      </FolderChoice>
      <FormRow>
        <input
          type="button"
          value="Restore"
          :disabled="busy || !picked || !!running || !folder.trim()"
          @click="run(restore(tidyPath(folder)))"
        />
      </FormRow>
    </template>
  </template>
</template>

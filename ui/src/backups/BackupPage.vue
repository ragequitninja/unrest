<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'

import { useAct, useAction } from '@/actions'
import { api, ApiError, message, must } from '@/api/client'
import type { BackupAppInput, BackupFolder, Docker, Measurement } from '@/api/types'
import { open } from '@/dialogs'
import AddApps from '@/dialogs/AddApps.vue'
import ChangeDestination from '@/dialogs/ChangeDestination.vue'
import RemoveBackup from '@/dialogs/RemoveBackup.vue'
import { changed, useDraft, useLeaveGuard } from '@/dirty'
import { useOperation } from '@/operations'
import ApplyRow from '@/pieces/ApplyRow.vue'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import PathField from '@/pieces/PathField.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import {
  appName,
  appOf,
  apps,
  arrayUp,
  backupOf,
  backups,
  copies,
  destinationOf,
  destinations,
  destName,
  docker,
  isVm,
  load,
  places,
  running,
  vms,
} from '@/store'
import { appsText, whereText } from '@/text/jobs'
import { list, num, plural, size } from '@/text/numbers'

import AppsTable from './AppsTable.vue'
import FoldersTable from './FoldersTable.vue'
import { appSize, fromBackup, newBackup, newName, overlap, tidyPath, toBackup, within } from './job'
import KeepFields from './KeepFields.vue'
import ScheduleFields from './ScheduleFields.vue'
import { runBackup } from './start'

const { id } = defineProps<{ id: string }>()
const router = useRouter()
const isNew = id === 'new'
const self = isNew ? undefined : id
const saved = computed(() => backupOf(id))
const usable = computed(() => destinations.value.filter((d) => d.state !== 'not_confirmed'))

const fresh = newBackup(usable.value[0]?.id)
const { form, base, dirty, reset } = useDraft(() => (isNew ? fresh : saved.value && fromBackup(saved.value)))
const guard = useLeaveGuard(() => dirty.value)
const saving = useAction()
const { busy: starting, act } = useAct()
onMounted(() => load('apps', 'places'))

const placeholder = computed(() => (form.value && isNew ? newName(form.value, backups.value.map((b) => b.name)) : ''))
const settingsSize = computed(() => {
  const s = places.value?.settings
  return s ? `About ${size(s.size)}` : ''
})

const found = reactive(new Map<string, BackupFolder>())
const folders = computed(() =>
  form.value!.folders.map(
    (path): BackupFolder =>
      found.get(path) ??
      saved.value?.folders.find((f) => f.path === path) ?? { path, kind: path.split('/').length > 4 ? 'folder' : 'share', label: path },
  ),
)
const measuring = useOperation()
async function measure() {
  const paths = folders.value.filter((f) => f.size === undefined).map((f) => f.path)
  if (!paths.length || !arrayUp.value) return
  try {
    const got = await measuring.run<Measurement>(async () =>
      must(await api.POST('/v1/folders/measure', { body: { paths } })),
    )
    for (const f of got?.folders ?? []) found.set(f.path, f)
  } catch {
    // It is measured again by the job's first run.
  }
}

const adding = ref('')
const why = ref('')
const looking = useAction()
watch(adding, () => (why.value = ''))
const add = (typed: string) =>
  looking.run(async () => {
    const path = tidyPath(typed)
    if (!path) return
    const inJob = form.value!.folders
    why.value = overlap(path, inJob)
    if (why.value) return
    try {
      const query = { path, for: 'backup' as const, ...(self ? { backup_id: self } : {}) }
      const got = must(await api.GET('/v1/folders', { params: { query } }))
      // The daemon goes by the job as it is saved, and overlap by the form.
      if (!got.pickable && got.reason !== 'in_backup') {
        why.value = got.text || 'This folder can\'t be backed up.'
        return
      }
    } catch (err) {
      why.value = message(err)
      return
    }
    form.value!.folders = [...inJob.filter((f) => !within(f, path)), path]
    adding.value = ''
    void measure()
  })

const containers = computed({
  get: () => form.value!.apps.filter((a) => !isVm(a.id)),
  set: (all) => (form.value!.apps = [...all, ...machines.value]),
})
const machines = computed({
  get: () => form.value!.apps.filter((a) => isVm(a.id)),
  set: (all) => (form.value!.apps = [...containers.value, ...all]),
})

const totalOf = (some: BackupAppInput[]) =>
  some
    .map((a) => appSize(appOf(a.id), a.skip))
    .reduce((sum, x) => ({ size: sum.size + x.size, files: sum.files + x.files }), { size: 0, files: 0 })
const appsTotal = computed(() => totalOf(form.value!.apps))
const total = computed(() => {
  const s = form.value!.settings ? places.value?.settings : undefined
  return {
    size: appsTotal.value.size + (s?.size ?? 0) + folders.value.reduce((n, f) => n + (f.size ?? 0), 0),
    files: appsTotal.value.files + (s?.files ?? 0) + folders.value.reduce((n, f) => n + (f.files ?? 0), 0),
  }
})
const holds = computed(() => form.value!.settings || form.value!.apps.length || form.value!.folders.length)

function pick(vm: boolean) {
  const list = vm ? machines : containers
  open(AddApps, {
    have: list.value.map((a) => a.id),
    self,
    vm,
    add: (ids: string[]) => {
      const more = ids.map((x) => ({ id: x, mode: 'stop' as const }))
      list.value = [...list.value, ...more].sort((a, b) => appName(a.id).localeCompare(appName(b.id)))
    },
  })
}
const cantPick = (d: Docker, name: string) => {
  if (d.state === 'on') return undefined
  return arrayUp.value ? `${name} isn't running` : `${name} runs only while the array is started`
}

const target = computed(() => destinationOf(form.value!.destination_id))
const onwards = computed(() =>
  copies.value
    .filter((c) => c.from_id === target.value?.id && (c.all || (self && c.backup_ids.includes(self))))
    .map((c) => destName(c.to_id)),
)

const leave = (name = 'backups') => {
  guard.free()
  void router.push({ name })
}

async function create() {
  const { exclude, ...input } = toBackup(form.value!)
  // Left empty, the usual ones apply.
  const body = { ...input, name: input.name || placeholder.value, ...(exclude?.length ? { exclude } : {}) }
  must(await api.POST('/v1/backups', { body }))
  await load('backups', 'copies', 'status', 'apps')
  leave(backups.value.length > 1 ? 'backups' : 'overview')
}

async function patch(agreed: boolean) {
  const body = changed(toBackup(form.value!), toBackup(base.value!))
  const params = { path: { id }, ...(agreed ? { query: { change_destination: true } } : {}) }
  must(await api.PATCH('/v1/backups/{id}', { params, body }))
  await load('backups', 'copies', 'status', 'apps')
  reset()
}

function ask() {
  open(ChangeDestination, {
    id,
    name: saved.value!.name,
    from: base.value!.destination_id,
    to: form.value!.destination_id,
    bytes: total.value.size,
    action: () => patch(true),
  })
}

const save = () =>
  saving.run(async () => {
    if (isNew) return create()
    const from = base.value!.destination_id
    const moves = !!from && from !== form.value!.destination_id
    if (moves && saved.value?.last_run) return ask()
    try {
      await patch(false)
    } catch (err) {
      if (!moves || !(err instanceof ApiError) || err.status !== 409) throw err
      ask()
    }
  })
</script>

<template>
  <p v-if="!form" class="lead">This backup job is no longer here.</p>
  <form v-else @submit.prevent="save">
    <TitleBar icon="history" :text="isNew ? 'Add Backup Job' : `Backup Job: ${saved?.name ?? base?.name}`" />
    <FormRow
      v-slot="{ id: field }"
      label="Name"
      help="What it is called on these pages. Renaming it keeps everything it has stored."
    >
      <input
        :id="field"
        v-model="form.name"
        type="text"
        maxlength="60"
        :placeholder="placeholder"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>

    <TitleBar icon="server" text="This Server's Settings" />
    <FormRow
      v-slot="{ id: field }"
      label="Back up the settings"
      help="The boot device holds the array and pool assignments, users, shares, network settings, plugins with their settings, container templates and the licence key. With it a new boot device can take over from a dead one. It holds passwords and keys too, and is always stored encrypted."
    >
      <select :id="field" v-model="form.settings">
        <option :value="true">Yes</option>
        <option :value="false">No</option>
      </select>
      <HintText v-if="settingsSize" :text="settingsSize" />
    </FormRow>

    <TitleBar icon="cubes" text="Docker Containers">
      <template v-if="containers.length" #right
        ><span class="aside"
          >{{ appsText(containers) }}{{ arrayUp ? ` · ${size(totalOf(containers).size)}` : '' }}</span
        ></template
      >
    </TitleBar>
    <AppsTable v-model="containers" :folders="form.folders" :self="self" @add="add" />
    <input
      type="button"
      value="Add Container"
      :disabled="docker.state !== 'on'"
      :title="cantPick(docker, 'Docker')"
      @click="pick(false)"
    />

    <TitleBar icon="desktop" text="Virtual Machines">
      <template v-if="machines.length" #right
        ><span class="aside"
          >{{ plural(machines.length, 'VM') }}{{ arrayUp ? ` · ${size(totalOf(machines).size)}` : '' }}</span
        ></template
      >
    </TitleBar>
    <AppsTable v-model="machines" :folders="form.folders" :self="self" vm />
    <input
      type="button"
      value="Add VM"
      :disabled="vms.state !== 'on'"
      :title="cantPick(vms, 'The VM manager')"
      @click="pick(true)"
    />

    <TitleBar icon="share-alt" text="Shares and Folders" />
    <FoldersTable
      :folders="folders"
      :measuring="measuring.running.value"
      @remove="(path) => (form!.folders = form!.folders.filter((f) => f !== path))"
    />
    <FormRow
      label="Add a share or folder"
      help="Pick a share, or a folder on a share, a pool or a disk. Containers and VMs are better added above: their data is then read while it doesn't change."
      plain
    >
      <template #default="{ label }">
        <span class="inline"
          ><PathField
            v-model="adding"
            purpose="backup"
            placeholder="/mnt/user/"
            :labelledby="label"
            @enter="add(adding)" /><input
            type="button"
            value="Add"
            :disabled="!arrayUp || looking.busy.value || !adding.trim()"
            @click="add(adding)"
        /></span>
        <span class="orange-text" role="status">{{ why }}</span>
      </template>
    </FormRow>
    <FormRow
      v-slot="{ id: field }"
      label="Exclusions"
      help="Folders and files left out of this job. What is already stored of them stays until the retention policy removes it."
    >
      <textarea
        :id="field"
        v-model="form.exclude"
        rows="4"
        spellcheck="false"
        placeholder="One on each line: a folder, such as downloads/incomplete, or a pattern, such as *.iso"
      />
    </FormRow>
    <FormRow label="In this job" plain>
      <HintText v-if="!arrayUp" text="Measured when the array is started." />
      <HintText v-else-if="!holds" text="Nothing chosen yet." />
      <HintText v-else
        ><b>{{ size(total.size) }}</b> in {{ num(total.files) }} files</HintText
      >
    </FormRow>

    <TitleBar icon="hdd-o" text="Destination" />
    <FormRow v-slot="{ id: field }" label="Back up to" help="To keep it in a second place as well, add a copy job.">
      <select :id="field" v-model="form.destination_id">
        <option v-if="!base?.destination_id" value="" disabled>Choose</option>
        <option v-for="d in usable" :key="d.id" :value="d.id">{{ d.name }}</option>
      </select>
      <HintText v-if="!target" warn text="No destination chosen. The job doesn't run until it has one." />
      <HintText v-else
        >{{ whereText(target) }}{{ arrayUp && target.free !== undefined ? ` · ${size(target.free)} free` : ''
        }}{{ onwards.length ? ` · copied from there to ${list(onwards)}` : '' }}</HintText
      >
    </FormRow>

    <TitleBar icon="clock-o" text="Schedule" />
    <ScheduleFields v-model="form.schedule" />
    <TitleBar icon="archive" text="Retention Policy" />
    <KeepFields v-model="form.keep" :schedule="form.schedule" />
    <TitleBar icon="sliders" text="Advanced" />
    <FormRow
      v-slot="{ id: field }"
      label="Extra options for restic"
      help="Added to every restic backup command this job runs, after its destination's, for what this page doesn't offer. A mistake in a value shows when the job next runs."
    >
      <input
        :id="field"
        v-model="form.extra_options"
        type="text"
        class="mono"
        placeholder="--read-concurrency=4"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>

    <FormRow v-if="isNew">
      <span v-if="saving.error.value" class="red-text" role="alert">{{ saving.error.value }}</span>
      <span class="buttons-spaced">
        <input type="submit" value="Add Backup Job" :disabled="saving.busy.value || !holds || !target" />
        <input type="button" value="Cancel" @click="leave()" />
      </span>
    </FormRow>
    <ApplyRow
      v-else
      :dirty="dirty"
      :busy="saving.busy.value"
      :valid="!!form.name.trim()"
      :error="saving.error.value"
      @reset="reset()"
      @done="leave()"
    >
      <input
        type="button"
        value="Back Up Now"
        :disabled="starting || dirty || !!running || !arrayUp || !!saved?.not_running"
        :title="dirty ? 'Apply or reset your changes first' : undefined"
        @click="act(() => runBackup(id))"
      />
      <input type="button" value="Remove" @click="open(RemoveBackup, { id, removed: leave })" />
    </ApplyRow>
  </form>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRouter } from 'vue-router'

import { useAct, useAction } from '@/actions'
import { api, must } from '@/api/client'
import { toOverview } from '@/dialogs/go'
import { useDraft, useLeaveGuard } from '@/dirty'
import ApplyRow from '@/pieces/ApplyRow.vue'
import DayTimeFields from '@/pieces/DayTimeFields.vue'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { arrayUp, destinations, load, running, settings, status } from '@/store'
import { dayLong } from '@/text/dates'
import { num, plural, size } from '@/text/numbers'

import DataFolderRow from './DataFolderRow.vue'
import { saveDataFolder } from './save'

const router = useRouter()
const { form, base, dirty, reset } = useDraft(
  () =>
    settings.value && status.value
      ? {
          settings: settings.value,
          folder: status.value.data_folder.path || status.value.data_folder.suggested || '',
          paused: status.value.paused,
        }
      : undefined,
)
const guard = useLeaveGuard(() => dirty.value)
const saving = useAction()
const { busy: starting, act } = useAct()

const differs = (key: 'settings' | 'folder' | 'paused') =>
  JSON.stringify(form.value![key]) !== JSON.stringify(base.value![key])

// Each part is a call of its own, and one that went through is stored even if
// the next is refused.
const save = () =>
  saving.run(async () => {
    const f = form.value!
    if (differs('folder')) {
      await saveDataFolder(f.folder)
      base.value!.folder = f.folder
    }
    if (differs('settings')) {
      const body = {
        ...f.settings,
        upload_limit: Math.max(0, Math.round(Number(f.settings.upload_limit) || 0)),
        mover_hours: Math.max(1, Math.round(Number(f.settings.mover_hours) || 1)),
      }
      settings.value = must(await api.PUT('/v1/settings', { body }))
      base.value!.settings = f.settings
    }
    if (differs('paused')) {
      must(await (f.paused ? api.POST('/v1/settings/pause') : api.POST('/v1/settings/resume')))
      base.value!.paused = f.paused
    }
    await load('status', 'settings', 'backups', 'copies')
    reset()
  })

const LIMITS = [0, 10, 20, 50, 100, 250]
const limits = computed(() => {
  const now = base.value!.settings.upload_limit
  return [...new Set([...LIMITS, now])].sort((a, b) => a - b)
})

const hours = computed(() => {
  const s = form.value!.settings
  const all = Array.from({ length: 24 }, (_, i) => `${String(i).padStart(2, '0')}:00`)
  return [...new Set([...all, s.limit_from, s.limit_to])].sort()
})

const have = computed(() => status.value!.cores)
const cores = computed(() => {
  const steps = [1, 2, 4, 8, 16, 32, 64].filter((n) => n < have.value)
  const now = base.value!.settings.cores
  return [...new Set([...steps, ...(now ? [now] : [])])].sort((a, b) => a - b)
})

const moverWait = computed({
  get: () => {
    const s = form.value!.settings
    return !s.wait_mover ? 'no' : s.mover_limit ? 'hours' : 'always'
  },
  set: (w) => {
    const s = form.value!.settings
    s.wait_mover = w !== 'no'
    if (s.wait_mover) s.mover_limit = w === 'hours'
  },
})

const remote = computed(() => (status.value?.space ?? []).filter((d) => d.kind !== 'disk'))
const cloudText = computed(() => {
  const s3 = remote.value.find((d) => d.kind === 's3' && d.tidy_download)
  return s3 && form.value!.settings.tidy_cloud === 'full'
    ? `The next pruning of ${s3.name} would download about ${size(s3.tidy_download!)}`
    : ''
})
const percentText = computed(() => {
  const n = form.value!.settings.check_percent
  const largest = [...remote.value].sort((a, b) => (b.stored ?? 0) - (a.stored ?? 0))[0]
  return largest?.stored ? `${n}% of ${largest.name} is about ${size((largest.stored * n) / 100)} downloaded each time` : ''
})

const tidy = () =>
  act(async () => {
    must(await api.POST('/v1/settings/tidy'))
    await load('runs')
    guard.free()
    toOverview()
  })
</script>

<template>
  <form v-if="form" @submit.prevent="save">
    <TitleBar icon="tachometer" text="Speed" />
    <FormRow
      v-slot="{ id }"
      label="Upload speed limit"
      help="Upload speed limit to destinations over a network. Does not apply for disk to disk backup or copy jobs."
    >
      <select :id="id" v-model.number="form.settings.upload_limit">
        <option v-for="n in limits" :key="n" :value="n">{{ n ? `${num(n)} Mbit/s` : 'No limit' }}</option>
      </select>
    </FormRow>
    <FormRow
      v-if="form.settings.upload_limit"
      v-slot="{ id }"
      label="Limit only between"
      help="Outside these hours backups upload at full speed."
    >
      <span
        ><select :id="id" v-model="form.settings.limit_hours" class="narrow">
          <option :value="true">These hours</option>
          <option :value="false">All day</option>
        </select>
        <template v-if="form.settings.limit_hours">
          <select v-model="form.settings.limit_from" class="narrow" aria-label="From">
            <option v-for="h in hours" :key="h">{{ h }}</option>
          </select>
          to
          <select v-model="form.settings.limit_to" class="narrow" aria-label="Until">
            <option v-for="h in hours" :key="h">{{ h }}</option>
          </select></template
        ></span
      >
    </FormRow>
    <FormRow
      v-slot="{ id }"
      label="Process priority"
      help="Low gives containers, VMs and file sharing the processor and the disks first. High takes them first, and can slow everything else down. Restores always run at normal priority."
    >
      <select :id="id" v-model="form.settings.priority">
        <option value="low">Low</option>
        <option value="normal">Normal</option>
        <option value="high">High</option>
      </select>
    </FormRow>
    <FormRow v-slot="{ id }" label="Processor cores to use">
      <select :id="id" v-model.number="form.settings.cores">
        <option v-for="n in cores" :key="n" :value="n">{{ plural(n, 'core') }}</option>
        <option :value="0">All</option>
      </select>
    </FormRow>

    <TitleBar icon="hdd-o" text="Array and Shares" />
    <FormRow
      v-slot="{ id }"
      label="While the mover runs"
      help="Applies to runs on a schedule. Back Up Now starts at once."
    >
      <select :id="id" v-model="moverWait">
        <option value="always">Wait indefinitely</option>
        <option value="hours">Wait limited</option>
        <option value="no">Don't wait</option>
      </select>
    </FormRow>
    <FormRow v-if="moverWait === 'hours'" v-slot="{ id }" label="Wait at most">
      <span
        ><input :id="id" v-model.number="form.settings.mover_hours" type="number" min="1" max="999" class="narrow" />
        {{ form.settings.mover_hours === 1 ? 'hour' : 'hours' }}</span
      >
    </FormRow>
    <FormRow v-slot="{ id }" label="During a parity check" help="Backing up makes the parity check take longer.">
      <select :id="id" v-model="form.settings.wait_parity">
        <option :value="false">Back up anyway</option>
        <option :value="true">Wait until it has finished</option>
      </select>
    </FormRow>
    <FormRow
      v-slot="{ id }"
      label="Read shares in full"
      help="On other runs a file is read only when its size or its date has changed. A few programs, VeraCrypt among them, change a file and put its date back, and only a full read finds that. Files on a pool or a disk don't need it."
    >
      <select :id="id" v-model="form.settings.full_read">
        <option value="weekly">Once a week</option>
        <option value="monthly">Once a month</option>
        <option value="never">Never</option>
      </select>
    </FormRow>

    <TitleBar icon="recycle" text="Pruning" />
    <FormRow
      v-slot="{ id }"
      label="Prune"
      help="Removes what expired backups no longer need, to free space at each destination. While it is disabled, that space stays in use."
    >
      <select :id="id" v-model="form.settings.tidy">
        <option value="daily">Daily</option>
        <option value="weekly">Weekly</option>
        <option value="never">Disabled</option>
      </select>
    </FormRow>
    <template v-if="form.settings.tidy !== 'never'">
      <DayTimeFields
        v-model:day="form.settings.tidy_day"
        v-model:time="form.settings.tidy_time"
        :weekly="form.settings.tidy === 'weekly'"
      />
      <FormRow
        v-slot="{ id }"
        label="On S3 storage"
        help="Without downloading removes only what is wholly unused. In full also rewrites what is partly used, which downloads some of it, and some providers charge for that."
      >
        <select :id="id" v-model="form.settings.tidy_cloud">
          <option value="light">Without downloading</option>
          <option value="full">In full</option>
        </select>
        <HintText v-if="cloudText" :text="cloudText" />
      </FormRow>
      <FormRow label="Next pruning" plain>
        <span class="inline"
          >{{ status?.next_tidy ? dayLong(status.next_tidy) : 'None planned' }}
          <input
            type="button"
            value="Prune Now"
            :disabled="starting || dirty || !destinations.length || !!running || !arrayUp"
            :title="dirty ? 'Apply or reset your changes first' : undefined"
            @click="tidy"
        /></span>
      </FormRow>
    </template>

    <TitleBar icon="stethoscope" text="Checking" />
    <FormRow
      v-slot="{ id }"
      label="Check backups"
      help="Reads some of each destination back and compares it with what was written, to prove it can be restored."
    >
      <select :id="id" v-model="form.settings.check">
        <option value="weekly">Every week</option>
        <option value="monthly">Every month</option>
        <option value="quarterly">Every 3 months</option>
        <option value="never">Never</option>
      </select>
    </FormRow>
    <FormRow v-slot="{ id }" label="Read back each time">
      <select :id="id" v-model.number="form.settings.check_percent">
        <option :value="1">1%</option>
        <option :value="5">5%</option>
        <option :value="10">10%</option>
        <option :value="25">25%</option>
        <option :value="100">All of it</option>
      </select>
      <HintText
        v-if="form.settings.check === 'never'"
        warn
        text="A backup that can't be read back is then found out only when you need it."
      />
      <HintText v-else-if="percentText" :text="percentText" />
    </FormRow>

    <TitleBar icon="bell-o" text="Warnings and Notifications" />
    <FormRow label="Notifications" plain>
      <a href="/Settings/Notifications">Notification Settings</a>
    </FormRow>
    <FormRow v-slot="{ id }" label="Warn me after" help="Warns when nothing has been backed up for this long.">
      <select :id="id" v-model.number="form.settings.warn_days">
        <option :value="1">1 day</option>
        <option :value="2">2 days</option>
        <option :value="3">3 days</option>
        <option :value="7">A week</option>
        <option :value="14">Two weeks</option>
      </select>
    </FormRow>
    <FormRow
      v-slot="{ id }"
      label="Run missed backups"
      help="If the server was off, or the array was stopped, when a backup was due, it runs as soon as it can."
    >
      <select :id="id" v-model="form.settings.catch_up">
        <option :value="true">Yes</option>
        <option :value="false">No</option>
      </select>
    </FormRow>

    <TitleBar icon="cog" text="General" />
    <FormRow
      v-slot="{ id }"
      label="Backups and copies"
      help="While paused nothing runs on schedule. Back Up Now and Copy Now still work, and you are still warned when nothing has been backed up."
    >
      <select :id="id" v-model="form.paused">
        <option :value="false">Run on schedule</option>
        <option :value="true">Paused</option>
      </select>
    </FormRow>
    <div id="data-folder"><DataFolderRow v-model="form.folder" /></div>
    <ApplyRow
      :dirty="dirty"
      :busy="saving.busy.value"
      valid
      :error="saving.error.value"
      @reset="reset()"
      @done="router.push({ name: 'overview' })"
    />
  </form>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { useRouter } from 'vue-router'

import { useAct, useAction } from '@/actions'
import { api, must } from '@/api/client'
import { optionExample } from '@/destinations/words'
import { open } from '@/dialogs'
import RemoveCopy from '@/dialogs/RemoveCopy.vue'
import { changed, useDraft, useLeaveGuard } from '@/dirty'
import ApplyRow from '@/pieces/ApplyRow.vue'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import StateText from '@/pieces/StateText.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import {
  arrayUp,
  backups,
  copyName,
  copyOf,
  destinationOf,
  destinations,
  destName,
  load,
  running,
} from '@/store'
import { copyState, holdsText } from '@/text/jobs'
import { size } from '@/text/numbers'

import { fromCopy, newCopy, toCopy } from './job'
import KeepFields from './KeepFields.vue'
import ScheduleFields from './ScheduleFields.vue'
import { runCopy } from './start'

const { id } = defineProps<{ id: string }>()
const router = useRouter()
const isNew = id === 'new'
const saved = computed(() => copyOf(id))
const usable = computed(() => destinations.value.filter((d) => d.state !== 'not_confirmed'))

// A copy starts from where backups go, to somewhere else.
const from = usable.value.find((d) => backups.value.some((b) => b.destination_id === d.id)) ?? usable.value[0]
const fresh = newCopy(from?.id, usable.value.find((d) => d !== from)?.id)
const { form, dirty, base, reset } = useDraft(() => (isNew ? fresh : saved.value && fromCopy(saved.value)))
const guard = useLeaveGuard(() => dirty.value)
const saving = useAction()
const { busy: starting, act } = useAct()

const there = computed(() => backups.value.filter((b) => b.destination_id === form.value?.from_id))
watch(
  () => form.value?.from_id,
  (now) => {
    if (form.value && now !== base.value?.from_id) form.value.backup_ids = []
  },
)
const valid = computed(() => {
  const f = form.value!
  return !!f.from_id && !!f.to_id && f.from_id !== f.to_id && (f.all || f.backup_ids.length > 0)
})

const leave = () => {
  guard.free()
  void router.push({ name: 'backups' })
}
const save = () =>
  saving.run(async () => {
    const input = toCopy(form.value!)
    if (isNew) must(await api.POST('/v1/copies', { body: input }))
    else {
      const body = changed(input, toCopy(base.value!))
      must(await api.PATCH('/v1/copies/{id}', { params: { path: { id } }, body }))
    }
    await load('copies', 'status')
    if (isNew) leave()
    else reset()
  })
</script>

<template>
  <p v-if="!form" class="lead">This copy job is no longer here.</p>
  <form v-else @submit.prevent="save">
    <TitleBar icon="files-o" :text="saved ? `Copy Job: ${copyName(saved)}` : 'Add Copy Job'" />
    <FormRow v-if="saved" label="State" plain>
      <span><StateText :state="copyState(saved, destName, arrayUp)" /></span>
      <span v-if="saved.problem" class="grey-text">{{ saved.problem }}</span>
    </FormRow>
    <FormRow v-slot="{ id: field }" label="Name" help="Left empty, it is named after its two ends.">
      <input
        :id="field"
        v-model="form.name"
        type="text"
        maxlength="60"
        :placeholder="`${destName(form.from_id)} to ${destName(form.to_id)}`"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>
    <FormRow v-slot="{ id: field }" label="Copy from">
      <select :id="field" v-model="form.from_id">
        <option v-for="d in usable" :key="d.id" :value="d.id">{{ d.name }}</option>
      </select>
    </FormRow>
    <FormRow
      v-slot="{ id: field }"
      label="To"
      help="A copy only adds. Nothing is deleted there because it expired at the first destination: the rule below does that."
    >
      <select :id="field" v-model="form.to_id">
        <option v-for="d in usable" :key="d.id" :value="d.id">{{ d.name }}</option>
      </select>
      <HintText v-if="form.from_id === form.to_id" warn text="From and to have to be two different destinations." />
      <HintText
        v-else-if="destinationOf(form.from_id)?.kind === 's3'"
        warn
        :text="`Copying from ${destName(form.from_id)} downloads everything it sends, and some providers charge for that. Backing up to a disk here first, and copying from it, avoids this.`"
      />
    </FormRow>

    <TitleBar icon="history" text="Which Backups" />
    <FormRow v-slot="{ id: field }" label="Copy">
      <select :id="field" v-model="form.all">
        <option :value="true">All backups there, including ones added later</option>
        <option :value="false">Only the ones I choose</option>
      </select>
    </FormRow>
    <FormRow v-if="!form.all" label="Backup jobs" plain>
      <label v-for="b in there" :key="b.id" class="tick"
        ><input v-model="form.backup_ids" type="checkbox" :value="b.id" /> {{ b.name }}
        <span class="grey-text">· {{ holdsText(b) }}{{ arrayUp ? ` · ${size(b.size)}` : '' }}</span></label
      >
      <span v-if="!there.length" class="grey-text">No backup job goes to {{ destName(form.from_id) }}.</span>
    </FormRow>

    <TitleBar icon="clock-o" text="Schedule" />
    <FormRow v-slot="{ id: field }" label="Copy runs">
      <select :id="field" v-model="form.mode">
        <option value="after">After each backup it carries</option>
        <option value="schedule">On its own schedule</option>
        <option value="manual">Only when I press Copy Now</option>
      </select>
    </FormRow>
    <ScheduleFields v-if="form.mode === 'schedule'" v-model="form.schedule" label="How often" />
    <TitleBar icon="archive" text="Retention Policy" />
    <KeepFields v-model="form.keep" :same-as="destName(form.from_id)" :only="destName(form.to_id)" />
    <TitleBar icon="sliders" text="Advanced" />
    <FormRow
      v-slot="{ id: field }"
      label="Extra options for restic"
      help="Added to every restic copy command this job runs, after its two destinations', for what this page doesn't offer. A mistake in a value shows when the job next runs."
    >
      <input
        :id="field"
        v-model="form.extra_options"
        type="text"
        class="mono"
        :placeholder="optionExample[destinationOf(form.to_id)?.kind ?? 'disk']"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>

    <FormRow v-if="isNew">
      <span v-if="saving.error.value" class="red-text" role="alert">{{ saving.error.value }}</span>
      <span class="buttons-spaced">
        <input type="submit" value="Add Copy Job" :disabled="saving.busy.value || !valid" />
        <input type="button" value="Cancel" @click="leave" />
      </span>
    </FormRow>
    <ApplyRow
      v-else
      :dirty="dirty"
      :busy="saving.busy.value"
      :valid="valid"
      :error="saving.error.value"
      @reset="reset()"
      @done="leave"
    >
      <input
        type="button"
        value="Copy Now"
        :disabled="starting || dirty || !!running || !arrayUp"
        :title="dirty ? 'Apply or reset your changes first' : undefined"
        @click="act(() => runCopy(id))"
      />
      <input type="button" value="Remove" @click="open(RemoveCopy, { id, removed: leave })" />
    </ApplyRow>
  </form>
</template>

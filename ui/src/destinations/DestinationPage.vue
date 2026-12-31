<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { RouterLink, useRouter } from 'vue-router'

import { useAct, useAction } from '@/actions'
import { api, must } from '@/api/client'
import { open } from '@/dialogs'
import CheckDestination from '@/dialogs/CheckDestination.vue'
import RecoverySheet from '@/dialogs/RecoverySheet.vue'
import RemoveDestination from '@/dialogs/RemoveDestination.vue'
import RepairDestination from '@/dialogs/RepairDestination.vue'
import { useDraft, useLeaveGuard } from '@/dirty'
import ApplyRow from '@/pieces/ApplyRow.vue'
import FormRow from '@/pieces/FormRow.vue'
import OpsRow from '@/pieces/OpsRow.vue'
import OpsTable from '@/pieces/OpsTable.vue'
import StateOrb from '@/pieces/StateOrb.vue'
import StateText from '@/pieces/StateText.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import ViewToggle from '@/pieces/ViewToggle.vue'
import { arrayUp, backups, copies, destinationOf, destName, load, running, settings } from '@/store'
import { dayAt, dayMonth, midSentence } from '@/text/dates'
import { num, plural, size } from '@/text/numbers'
import { checkText, damaged, destState } from '@/text/states'

import AdvancedFields from './AdvancedFields.vue'
import DestinationFields from './DestinationFields.vue'
import { details, filled, fromDestination, needsTest, toInput } from './draft'
import KeyPane from './KeyPane.vue'
import TestBox from './TestBox.vue'
import { testSaved } from './testing'
import { useTest } from './useTest'
import { providers } from './words'

const { id } = defineProps<{ id: string }>()
const router = useRouter()
const d = computed(() => destinationOf(id))
const users = computed(() => backups.value.filter((b) => b.destination_id === id))
const links = computed(() => copies.value.filter((c) => c.from_id === id || c.to_id === id))
const busy = computed(() => !!running.value || !arrayUp.value)
const state = computed(() => destState(d.value!, arrayUp.value))
const known = computed(() => arrayUp.value && d.value?.state !== 'not_confirmed')
const jobs = computed(() => users.value.length + links.value.length)

const advanced = ref(false)
const { form, base, dirty, reset } = useDraft(() => d.value && fromDestination(d.value))
const guard = useLeaveGuard(() => dirty.value)
const test = useTest(() => form.value!, id)
const saving = useAction()
watch(
  () => form.value && details(form.value),
  () => test.shown.value && test.forget(),
)

const save = (tested = false) =>
  saving.run(async () => {
    if (needsTest(form.value!, base.value!) && !tested && !(await test.start())) return
    must(await api.PUT('/v1/destinations/{id}', { params: { path: { id } }, body: toInput(form.value!, d.value!.name) }))
    await load('destinations', 'status')
    reset()
    test.forget()
  })
async function accept() {
  if (await test.accept()) await save(true)
}
function undo() {
  test.forget()
  reset()
}

const key = shallowRef('')
const showing = useAct()
const showKey = () =>
  showing.act(async () => {
    const answer = must(await api.POST('/v1/destinations/{id}/recovery-key', { params: { path: { id } } }))
    key.value = answer.recovery_key
  })
async function confirm(passphrase?: string) {
  must(
    await api.POST('/v1/destinations/{id}/recovery-key/confirm', {
      params: { path: { id } },
      body: passphrase ? { passphrase } : {},
    }),
  )
  key.value = ''
  await load('destinations', 'status')
}

const testing = ref(false)
async function look() {
  testing.value = true
  await testSaved(id)
  testing.value = false
}

const often: Record<string, string> = {
  weekly: 'Runs every week by itself.',
  monthly: 'Runs every month by itself.',
  quarterly: 'Runs every 3 months by itself.',
  never: 'It never runs by itself: that is turned off under Settings.',
}
const leave = () => {
  guard.free()
  void router.push({ name: 'destinations' })
}
</script>

<template>
  <p v-if="!d || !form" class="lead">This destination is no longer here.</p>
  <form v-else @submit.prevent="save()">
    <ViewToggle v-model="advanced" />
    <TitleBar icon="hdd-o" :text="`Destination: ${d.name}`" />
    <dl class="facts">
      <dt>State:</dt>
      <dd>
        <span><StateText :state="state" /></span>
      </dd>
      <template v-if="known">
        <dt>Space:</dt>
        <dd>
          {{ d.stored ? `${size(d.stored)} stored` : 'Nothing stored yet'
          }}{{ d.free === undefined ? '' : ` · ${size(d.free)} free` }}
        </dd>
      </template>
      <dt>Used by:</dt>
      <dd>
        <span v-if="users.length"
          ><template v-for="(b, i) in users" :key="b.id"
            >{{ i ? ', ' : ''
            }}<RouterLink class="localURL" :to="{ name: 'backup', params: { id: b.id } }">{{ b.name }}</RouterLink></template
          ></span
        >
        <span v-else>No backup job</span>
      </dd>
      <template v-if="links.length">
        <dt>Copies:</dt>
        <dd>
          <span v-for="c in links" :key="c.id"
            ><RouterLink class="localURL" :to="{ name: 'copy', params: { id: c.id } }">{{
              c.to_id === id ? `Receives copies from ${destName(c.from_id)}` : `Copied to ${destName(c.to_id)}`
            }}</RouterLink></span
          >
        </dd>
      </template>
      <template v-if="known">
        <dt>Backups held:</dt>
        <dd>
          {{ num(d.held) }}{{ d.held_elsewhere ? `, ${num(d.held_elsewhere)} of them made by other servers` : '' }}
        </dd>
        <dt>Last backup:</dt>
        <dd>{{ d.last_backup ? dayAt(d.last_backup) : 'Not yet' }}</dd>
        <dt>Last check:</dt>
        <dd>
          <span :class="{ 'red-text': damaged(d) }">{{ checkText(d.last_check) }}</span>
        </dd>
      </template>
      <dt>Recovery key:</dt>
      <dd>
        <span v-if="d.key_saved"
          ><span class="green-text">Saved</span> · confirmed on {{ dayMonth(d.key_saved) }}</span
        >
        <template v-else>
          <span class="orange-text">Not confirmed yet. Nothing is backed up here until you have saved it.</span>
          <span v-if="!key"
            ><input type="button" value="Show the Key" :disabled="showing.busy.value" @click="showKey"
          /></span>
        </template>
      </dd>
    </dl>

    <KeyPane
      v-if="key && !d.key_saved"
      :id="id"
      :name="d.name"
      :kind="d.kind"
      :recovery-key="key"
      :confirm="confirm"
      verb="Confirm"
    />

    <TitleBar icon="pencil" text="Settings" />
    <FormRow v-slot="{ id: field }" label="Name">
      <input :id="field" v-model="form.name" type="text" maxlength="60" autocomplete="off" spellcheck="false" />
    </FormRow>
    <DestinationFields v-model="form" :saved="d" />
    <AdvancedFields v-if="advanced" v-model="form" />
    <TestBox v-if="test.shown.value" :test="test" :draft="form" @accept="accept" />
    <ApplyRow
      :dirty="dirty"
      :busy="saving.busy.value || test.running.value"
      :valid="!!form.name.trim() && filled(form, true)"
      :error="saving.error.value"
      @reset="undo"
      @done="leave"
    />

    <TitleBar icon="stethoscope" text="Check and Repair" />
    <OpsTable>
      <OpsRow>
        <template #buttons
          ><input
            type="button"
            :value="testing ? 'Testing' : 'Test'"
            :disabled="busy || testing || dirty"
            :title="dirty ? 'Apply or reset your changes first' : undefined"
            @click="look"
        /></template>
      </OpsRow>
      <OpsRow>
        <template v-if="known" #state>{{
          d.last_check ? `Last checked ${midSentence(dayAt(d.last_check.at))}` : 'Not checked yet'
        }}</template>
        <template #buttons
          ><input
            type="button"
            value="Check"
            :disabled="busy || !d.key_saved || !d.stored"
            @click="open(CheckDestination, { id })"
        /></template>
        {{ settings && often[settings.check] }}
      </OpsRow>
      <OpsRow>
        <template v-if="known && d.last_check" #state
          ><template v-if="damaged(d)"
            ><StateOrb tone="failed" />Damage found in {{ plural(d.last_check.damaged ?? 0, 'piece') }}</template
          ><template v-else>No damage found</template></template
        >
        <template #buttons
          ><input
            type="button"
            value="Repair"
            :disabled="busy || !damaged(d)"
            @click="open(RepairDestination, { id })"
        /></template>
      </OpsRow>
      <OpsRow>
        <template v-if="d.key_saved" #state>Key saved on {{ dayMonth(d.key_saved) }}</template>
        <template #buttons
          ><input type="button" value="Recovery Sheet" @click="open(RecoverySheet, { id, name: d.name })"
        /></template>
      </OpsRow>
      <OpsRow>
        <template #state>{{ jobs ? `Used by ${plural(jobs, 'job')}` : 'Not used by any job' }}</template>
        <template #buttons
          ><input type="button" value="Remove" @click="open(RemoveDestination, { id, removed: leave })"
        /></template>
      </OpsRow>
    </OpsTable>
  </form>
</template>

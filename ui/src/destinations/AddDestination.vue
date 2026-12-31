<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'

import { useAction } from '@/actions'
import { api, message, must } from '@/api/client'
import type { Destination, DestinationKind, HeldBackup, OpenedDestination } from '@/api/types'
import { useLeaveGuard } from '@/dirty'
import { useOperation } from '@/operations'
import FormRow from '@/pieces/FormRow.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import ViewToggle from '@/pieces/ViewToggle.vue'
import { arrayUp, backups, destinations, load, noFolder, places } from '@/store'
import { freeName } from '@/text/numbers'

import AdvancedFields from './AdvancedFields.vue'
import DestinationFields from './DestinationFields.vue'
import { defaultName, details, filled, newDraft, toInput, trust as setTrust } from './draft'
import HeldTable from './HeldTable.vue'
import KeyPane from './KeyPane.vue'
import TestBox from './TestBox.vue'
import { useTest } from './useTest'
import { kinds } from './words'

const { connect } = defineProps<{ connect: boolean }>()
const router = useRouter()
onMounted(() => load('places'))

const connecting = ref(connect)
const advanced = ref(false)
const d = ref(newDraft())
const test = useTest(() => d.value)

const place = computed(() => {
  const p = places.value
  return [...(p?.devices ?? []), ...(p?.pools ?? []), ...(p?.disks ?? [])].find((x) => x.path === d.value.disk.place)
})
const fallback = computed(() => {
  const name = defaultName(d.value, place.value)
  const taken = destinations.value.filter((x) => x.id !== created.value?.destination.id).map((x) => x.name)
  const usual = taken.includes(name) && d.value.kind === 'disk' ? (place.value?.label ?? name) : name
  return freeName(usual, taken)
})

// A new destination is made as soon as its test passes, since the daemon makes
// its key. Until the key is confirmed nothing uses it, and leaving takes it away.
const created = shallowRef<{ destination: Destination; recovery_key: string }>()
const making = useAction()

const typed = ref('')
const held = shallowRef<HeldBackup[]>()
const opening = useOperation()
const openError = ref('')
const adding = useAction()

function discard() {
  const id = created.value?.destination.id
  created.value = undefined
  if (!id) return
  api
    .DELETE('/v1/destinations/{id}', { params: { path: { id }, query: { stored: 'keep' } } })
    .catch(() => {})
    .finally(() => load('destinations', 'status'))
}

function forget() {
  test.forget()
  discard()
  held.value = undefined
  openError.value = ''
}
watch(
  () => details(d.value),
  () => {
    setTrust(d.value)
    if (test.shown.value) forget()
  },
)
watch(connecting, forget)

async function passed(ok: boolean) {
  if (!ok || connecting.value || test.result.value?.existing) return
  await making.run(async () => {
    const tested = details(d.value)
    const body = toInput(d.value, fallback.value)
    const answer = must(await api.POST('/v1/destinations', { body }))
    created.value = { destination: answer.destination, recovery_key: answer.recovery_key ?? '' }
    if (tested !== details(d.value) || gone) discard()
  })
}
// The daemon says no to some folders before it tries them.
const refusal = computed(() => (d.value.kind === 'disk' && test.refused.value ? test.error.value : ''))
const start = async () => {
  discard()
  held.value = undefined
  await passed(await test.start())
}

const guard = useLeaveGuard(
  () => !!created.value || test.shown.value,
  "The destination isn't added yet. What you filled in is lost, and so is its recovery key if you were given one.",
)
let gone = false
onUnmounted(() => {
  gone = true
  discard()
})

const leave = () => {
  guard.free()
  return router.push({ name: 'destinations' })
}

async function confirm(passphrase?: string) {
  const { destination } = created.value!
  const path = { id: destination.id }
  const input = toInput(d.value, fallback.value)
  if (input.name !== destination.name) must(await api.PUT('/v1/destinations/{id}', { params: { path }, body: input }))
  must(
    await api.POST('/v1/destinations/{id}/recovery-key/confirm', {
      params: { path },
      body: passphrase ? { passphrase } : {},
    }),
  )
  created.value = undefined
  await load('destinations', 'status')
  guard.free()
  await router.push({ name: backups.value.length ? 'destinations' : 'overview' })
}

const existing = () => ({ ...toInput(d.value, fallback.value), recovery_key: typed.value.trim() })

async function openHeld() {
  openError.value = ''
  try {
    const got = await opening.run<OpenedDestination>(async () =>
      must(await api.POST('/v1/destinations/open', { body: existing() })),
    )
    held.value = got?.held
  } catch (err) {
    openError.value = message(err)
  }
}
watch(typed, () => (held.value = undefined))

const connectNow = () =>
  adding.run(async () => {
    must(await api.POST('/v1/destinations', { body: existing() }))
    await load('destinations', 'status')
    await leave()
  })
</script>

<template>
  <p v-if="!arrayUp" class="lead">The array is stopped. Start it to add a destination.</p>
  <p v-else-if="noFolder" class="lead">
    Choose a data folder under
    <RouterLink class="localURL" :to="{ name: 'settings', query: { at: 'data-folder' } }">Settings</RouterLink> first.
  </p>
  <form v-else @submit.prevent>
    <ViewToggle v-model="advanced" />
    <TitleBar icon="hdd-o" :text="connecting ? 'Connect to Existing Backups' : 'Add Destination'" />
    <FormRow
      v-slot="{ id }"
      label="Backups there"
      help="Connect to backups this server made before a reinstall, or that another server made, with their recovery key."
    >
      <select :id="id" v-model="connecting">
        <option :value="false">None yet: start new ones</option>
        <option :value="true">There are some already: connect to them</option>
      </select>
    </FormRow>
    <FormRow v-slot="{ id }" label="Kind">
      <select :id="id" v-model="d.kind">
        <option v-for="(name, k) in kinds" :key="k" :value="k">{{ name }}</option>
      </select>
    </FormRow>
    <FormRow v-slot="{ id }" label="Name" help="What it is called on these pages.">
      <input
        :id="id"
        v-model="d.name"
        type="text"
        maxlength="60"
        :placeholder="fallback"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>
    <DestinationFields v-model="d" :refusal="refusal" />
    <AdvancedFields v-if="advanced" v-model="d" />

    <TestBox
      v-if="test.shown.value && !refusal"
      :test="test"
      :draft="d"
      :connect="connecting"
      @accept="test.accept().then(passed)"
      @connect="connecting = true"
    />
    <FormRow>
      <span v-if="making.error.value" class="red-text" role="alert">{{ making.error.value }}</span>
      <span class="buttons-spaced">
        <input
          type="button"
          :value="test.shown.value && !test.running.value && !test.trust.value ? 'Test Again' : 'Test'"
          :disabled="test.running.value || !!test.trust.value || making.busy.value || !filled(d)"
          @click="start"
        />
        <input type="button" value="Cancel" @click="leave" />
      </span>
    </FormRow>

    <KeyPane
      v-if="created"
      :id="created.destination.id"
      :key="created.destination.id"
      :name="d.name.trim() || fallback"
      :kind="d.kind"
      :recovery-key="created.recovery_key"
      :confirm="confirm"
    />

    <template v-if="connecting && test.result.value?.existing">
      <TitleBar icon="key" text="Recovery Key" />
      <FormRow v-slot="{ id }" label="Recovery key">
        <input
          :id="id"
          v-model="typed"
          type="text"
          class="mono"
          placeholder="From its recovery sheet"
          autocomplete="off"
          spellcheck="false"
        />
      </FormRow>
      <HeldTable v-if="held" :held="held" />
      <FormRow>
        <span v-if="openError || adding.error.value" class="red-text" role="alert">{{
          openError || adding.error.value
        }}</span>
        <span v-if="held" class="buttons-spaced">
          <input type="button" value="Connect" :disabled="adding.busy.value" @click="connectNow" />
          <input type="button" value="Cancel" @click="leave" />
        </span>
        <input
          v-else
          type="button"
          :value="opening.running.value ? 'Opening' : 'Open'"
          :disabled="opening.running.value || !typed.trim()"
          @click="openHeld"
        />
      </FormRow>
    </template>
  </form>
</template>

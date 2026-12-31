<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'

import { api, message, must } from '@/api/client'
import type { Holder, RestoreSource, Snapshot } from '@/api/types'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import { backupOf } from '@/store'
import { dateOption } from '@/text/dates'
import { keptGroup } from '@/text/jobs'

import { holderText, type Picked, type Wanted } from './restore'

// Which backup to restore from, and as on which date.
const { sources, wanted } = defineProps<{ sources: RestoreSource[]; wanted?: Wanted }>()
const picked = defineModel<Picked | undefined>({ required: true })

interface Option {
  key: string
  source: RestoreSource
  holder: Holder
}
const options = computed<Option[]>(() =>
  sources.flatMap((source) =>
    source.holders
      .filter((h) => !h.away)
      .map((holder) => ({
        key: [source.source, holder.destination_id, holder.host, holder.backup_id].join(' '),
        source,
        holder,
      })),
  ),
)
// foreign is the only one there is, made by another server.
const foreign = computed(() => {
  const [one, more] = options.value
  return one && !more && !one.holder.this_server ? one.holder : undefined
})
// Two servers can each have a backup of the same id.
const holds = (h: Holder, w: Wanted) =>
  h.destination_id === w.destination_id && h.backup_id === w.backup_id && h.host === w.host
const key = ref('')
const option = computed(() => options.value.find((o) => o.key === key.value))
watch(
  [options, () => wanted],
  ([now], before) => {
    const want = wanted !== before[1] ? wanted : undefined
    const found = want && now.find((o) => holds(o.holder, want))
    if (found) key.value = found.key
    else if (!option.value) key.value = now[0]?.key ?? ''
  },
  { immediate: true },
)

const snapshots = shallowRef<Snapshot[]>()
const date = ref('')
const error = ref('')
let asked = 0

watch(
  [key, () => wanted],
  async () => {
    const o = option.value
    const mine = ++asked
    snapshots.value = undefined
    error.value = date.value = ''
    if (!o) return
    try {
      const query = {
        destination_id: o.holder.destination_id,
        backup_id: o.holder.backup_id,
        source: o.source.source,
        ...(o.holder.this_server ? {} : { host: o.holder.host }),
      }
      const got = must(await api.GET('/v1/restore/snapshots', { params: { query } })).snapshots
      if (mine !== asked) return
      snapshots.value = got
      date.value = got.find((s) => s.id === wanted?.snapshot)?.id ?? got[0]?.id ?? ''
    } catch (err) {
      if (mine === asked) error.value = message(err)
    }
  },
  { immediate: true },
)

const groups = computed(() => {
  const h = option.value?.holder
  const keep = h?.this_server ? backupOf(h.backup_id)?.keep : undefined
  const out: { title: string; dates: Snapshot[] }[] = []
  for (const s of snapshots.value ?? []) {
    const title = keptGroup(s.kept, keep)
    const last = out.at(-1)
    if (last && (!title || last.title === title)) last.dates.push(s)
    else out.push({ title: title || 'Kept', dates: [s] })
  }
  return out
})

watch(
  [option, date],
  () => {
    const snapshot = snapshots.value?.find((s) => s.id === date.value)
    const o = option.value
    if (picked.value?.snapshot.id === snapshot?.id && picked.value?.holder === o?.holder) return
    picked.value = o && snapshot ? { source: o.source, holder: o.holder, snapshot } : undefined
  },
  { immediate: true },
)
</script>

<template>
  <FormRow v-slot="{ id }" label="Kept by" help="The nearest place is offered first." :plain="!!foreign || !options.length">
    <span v-if="foreign">{{ holderText(foreign) }}</span>
    <select v-else-if="options.length" :id="id" v-model="key">
      <option v-for="o in options" :key="o.key" :value="o.key">{{ holderText(o.holder) }}</option>
    </select>
    <span v-else class="orange-text">Only on destinations that can't be reached now.</span>
  </FormRow>
  <FormRow v-if="option" v-slot="{ id }" label="As on">
    <select :id="id" v-model="date" :disabled="!snapshots?.length">
      <option v-if="!snapshots?.length" value="">{{ snapshots ? 'None' : error ? '' : 'Loading' }}</option>
      <optgroup v-for="g in groups" :key="g.title" :label="g.title">
        <option v-for="s in g.dates" :key="s.id" :value="s.id">{{ dateOption(s.time) }}</option>
      </optgroup>
    </select>
    <HintText v-if="error" warn :text="error" />
  </FormRow>
</template>

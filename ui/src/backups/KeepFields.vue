<script setup lang="ts">
import { computed } from 'vue'

import type { KeepRule, Schedule } from '@/api/types'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import { keepCount, keepText, presets, type Preset } from '@/text/jobs'
import { plural } from '@/text/numbers'

// sameAs is, for a copy, where its backups come from, and only the place the
// rule is for.
const { schedule, sameAs, only } = defineProps<{ schedule?: Schedule; sameAs?: string; only?: string }>()
const k = defineModel<KeepRule>({ required: true })

const preset = computed({
  get: () => k.value.preset,
  set: (p) => (k.value = { ...k.value, ...presets[p as Preset], preset: p }),
})
const spans = [
  ['days', 'Every backup for'],
  ['weeks', 'One a week for'],
  ['months', 'One a month for'],
  ['years', 'One a year for'],
] as const
const text = computed(() => {
  if (k.value.preset === 'same') return ''
  const rule = keepText(k.value)
  return schedule ? `${rule}. About ${plural(keepCount(k.value, schedule), 'backup')}.` : `${rule}. On ${only} only.`
})
</script>

<template>
  <FormRow
    v-slot="{ id }"
    label="Keep"
    help="Older backups are thinned out by this rule. Each one that stays is complete: none depends on another, so any date can be restored on its own."
  >
    <select :id="id" v-model="preset">
      <option v-if="sameAs" value="same">The same as on {{ sameAs }}</option>
      <option value="recommended">Recommended</option>
      <option value="fewer">Fewer</option>
      <option value="more">More</option>
      <option value="custom">Choose</option>
    </select>
    <HintText v-if="text" :text="text" />
  </FormRow>
  <template v-if="k.preset === 'custom'">
    <FormRow v-for="[unit, title] in spans" :key="unit" v-slot="{ id }" :label="title">
      <span><input :id="id" v-model.number="k[unit]" type="number" min="0" max="999" class="narrow" /> {{ unit }}</span>
    </FormRow>
  </template>
</template>

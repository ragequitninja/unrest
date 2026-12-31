<script setup lang="ts">
import DayTimeFields from '@/pieces/DayTimeFields.vue'
import FormRow from '@/pieces/FormRow.vue'

import type { FullSchedule } from './job'

const { label = 'Runs' } = defineProps<{ label?: string }>()
const s = defineModel<FullSchedule>({ required: true })

const everies = [2, 3, 4, 6, 12]
</script>

<template>
  <FormRow
    v-slot="{ id }"
    :label="label"
    help="A run missed because the server was off or the array was stopped starts as soon as it can, unless that is turned off under Settings."
  >
    <select :id="id" v-model="s.frequency">
      <option value="hourly">Hourly</option>
      <option value="daily">Daily</option>
      <option value="weekly">Weekly</option>
    </select>
  </FormRow>
  <FormRow v-if="s.frequency === 'hourly'" v-slot="{ id }" label="Every">
    <select :id="id" v-model.number="s.every">
      <option :value="1">Every hour</option>
      <option v-for="n in everies" :key="n" :value="n">Every {{ n }} hours</option>
    </select>
  </FormRow>
  <DayTimeFields v-else v-model:day="s.day" v-model:time="s.time" :weekly="s.frequency === 'weekly'" />
</template>

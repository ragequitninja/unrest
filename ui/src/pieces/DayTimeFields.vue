<script setup lang="ts">
import { computed } from 'vue'

import type { Schedule } from '@/api/types'
import { cap } from '@/text/numbers'

import FormRow from './FormRow.vue'

defineProps<{ weekly: boolean }>()
const day = defineModel<NonNullable<Schedule['day']>>('day', { required: true })
const time = defineModel<string>('time', { required: true })

const two = (n: number) => String(n).padStart(2, '0')
const hours = Array.from({ length: 24 }, (_, i) => two(i))
const minutes = Array.from({ length: 12 }, (_, i) => two(i * 5))
const days = ['monday', 'tuesday', 'wednesday', 'thursday', 'friday', 'saturday', 'sunday']

const hour = computed({
  get: () => time.value.slice(0, 2),
  set: (h) => (time.value = `${h}:${minute.value}`),
})
const minute = computed({
  get: () => time.value.slice(3),
  set: (m) => (time.value = `${hour.value}:${m}`),
})
// A time set elsewhere can be between the steps of five.
const shownMinutes = computed(() => [...new Set([...minutes, minute.value])].sort())
</script>

<template>
  <FormRow v-if="weekly" v-slot="{ id }" label="Day of the week">
    <select :id="id" v-model="day">
      <option v-for="d in days" :key="d" :value="d">{{ cap(d) }}</option>
    </select>
  </FormRow>
  <FormRow v-slot="{ id }" label="Time of the day">
    <span
      ><select :id="id" v-model="hour" class="narrow" aria-label="Hour">
        <option v-for="h in hours" :key="h">{{ h }}</option>
      </select>
      <select v-model="minute" class="narrow" aria-label="Minutes">
        <option v-for="m in shownMinutes" :key="m">{{ m }}</option>
      </select>
      (HH:MM)</span
    >
  </FormRow>
</template>

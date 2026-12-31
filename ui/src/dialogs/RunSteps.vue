<script setup lang="ts">
import type { RunStep } from '@/api/types'
import { size } from '@/text/numbers'
import { stepName, stepNote } from '@/text/runs'

defineProps<{ steps: RunStep[]; ended?: boolean }>()

const icons: Record<RunStep['state'], string> = {
  waiting: 'circle-o fa-fw grey-text',
  running: 'circle-o-notch fa-fw fa-spin blue-orb',
  done: 'check fa-fw green-orb',
  warnings: 'exclamation fa-fw yellow-orb',
  failed: 'times fa-fw red-orb',
  skipped: 'minus fa-fw grey-text',
}
</script>

<template>
  <table class="unraid">
    <tbody>
      <tr v-for="(s, i) in steps" :key="i">
        <td><i :class="`fa fa-${icons[s.state]}`" aria-hidden="true" /> {{ stepName(s) }}</td>
        <td class="grey-text wrap">{{ stepNote(s, ended) }}</td>
        <td class="end">{{ s.added === undefined || s.state === 'waiting' ? '' : `${size(s.added)} new` }}</td>
      </tr>
    </tbody>
  </table>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'

import { useAction } from '@/actions'
import { api, must } from '@/api/client'
import type { Backup } from '@/api/types'
import { close } from '@/dialogs'
import DialogBox from '@/pieces/DialogBox.vue'
import { backups, copies, load } from '@/store'
import { midSentence, ranAt } from '@/text/dates'
import { holdsText } from '@/text/jobs'

import { toOverview } from './go'

const jobs = computed(() => backups.value.filter((b) => !b.not_running))
const following = computed(() => copies.value.some((c) => c.when.mode === 'after'))

// One that runs less often than daily usually can wait.
const often = (b: Backup) => b.schedule.frequency !== 'weekly'
const picked = ref(jobs.value.filter((b) => often(b) || !b.last_run).map((b) => b.id))
if (!picked.value.length) picked.value = jobs.value.map((b) => b.id)
const withCopies = ref(true)

function lastRun(b: Backup): string {
  const r = b.last_run
  if (!r) return 'Not run yet'
  return `Last run ${midSentence(ranAt(r.started ?? r.queued))}`
}

const { busy, error, run } = useAction()
const start = () =>
  run(async () => {
    const body = { backup_ids: picked.value, copies: following.value && withCopies.value }
    must(await api.POST('/v1/backups/run', { body }))
    await load('runs')
    toOverview()
  })
</script>

<template>
  <DialogBox title="Back Up Now">
    <table class="unraid">
      <tbody>
        <tr v-for="b in jobs" :key="b.id">
          <td>
            <label class="tick"><input v-model="picked" type="checkbox" :value="b.id" /> {{ b.name }}</label>
          </td>
          <td class="grey-text">{{ holdsText(b) }}</td>
          <td class="grey-text">{{ lastRun(b) }}</td>
        </tr>
      </tbody>
    </table>
    <p v-if="following">
      <label class="tick"><input v-model="withCopies" type="checkbox" /> Then run the copies that follow them</label>
    </p>
    <p v-if="error" class="red-text" role="alert">{{ error }}</p>
    <template #buttons>
      <button type="button" :disabled="busy || !picked.length" @click="start">Back Up Now</button>
      <button type="button" @click="close">Cancel</button>
    </template>
  </DialogBox>
</template>

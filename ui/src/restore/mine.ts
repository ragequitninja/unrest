import { ref, watch } from 'vue'

import type { Run } from '@/api/types'
import { lastRun, load, runs } from '@/store'

// mine is the restore last started from this page, until the owner closes how
// it went. It stays while other tabs are open.
export const mine = ref<Run>()

watch([lastRun, runs], () => {
  const id = mine.value?.id
  if (!id) return
  const now = lastRun.value?.id === id ? lastRun.value : runs.value.find((r) => r.id === id)
  if (now) mine.value = now
})

export async function began(run: Run) {
  mine.value = run
  await load('runs')
  scrollTo({ top: 0 })
}

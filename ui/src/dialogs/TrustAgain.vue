<script setup lang="ts">
import { computed } from 'vue'

import { api, must } from '@/api/client'
import type { Trust } from '@/api/types'
import { fromDestination, toInput, trust as setTrust } from '@/destinations/draft'
import AskBox from '@/pieces/AskBox.vue'
import { destinationOf, load } from '@/store'

const { id, trust } = defineProps<{ id: string; trust: Trust }>()
const d = computed(() => destinationOf(id))
const what = computed(() => (trust.kind === 'host_key' ? 'server' : 'certificate'))

async function accept() {
  const draft = fromDestination(d.value!)
  setTrust(draft, trust.fingerprint)
  must(await api.PUT('/v1/destinations/{id}', { params: { path: { id } }, body: toInput(draft) }))
  await load('destinations', 'status')
}
</script>

<template>
  <AskBox :title="`${d?.name} is not what was trusted`" :confirm="`Trust This ${what === 'server' ? 'Server' : 'Certificate'}`" :action="accept">
    <p>
      The {{ what }}'s fingerprint is now <span class="mono">{{ trust.fingerprint }}</span>
    </p>
    <p>That is expected after it was reinstalled or its certificate renewed. If neither happened, find out why first.</p>
  </AskBox>
</template>

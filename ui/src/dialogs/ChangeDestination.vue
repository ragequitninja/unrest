<script setup lang="ts">
import { computed } from 'vue'

import AskBox from '@/pieces/AskBox.vue'
import { copies, destName } from '@/store'
import { size } from '@/text/numbers'

const { id, name, from, to, bytes, action } = defineProps<{
  id: string
  name: string
  from: string
  to: string
  bytes: number
  action: () => Promise<unknown>
}>()
const carried = computed(() => copies.value.some((c) => c.from_id === from && c.carries.includes(id)))
</script>

<template>
  <AskBox :title="`Back up ${name} to ${destName(to)}?`" confirm="Change" busy-label="Changing" :action="action">
    <p>
      <b>Its backups so far stay on {{ destName(from) }}.</b> They can still be restored, until you delete them.
    </p>
    <p>
      The next run is a first backup to {{ destName(to) }}: all {{ bytes ? size(bytes) : 'of it' }} is sent, apart from
      files already stored there.
    </p>
    <p v-if="carried">The copy from {{ destName(from) }} stops carrying it.</p>
  </AskBox>
</template>

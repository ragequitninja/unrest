<script setup lang="ts">
import { computed } from 'vue'

import FormRow from '@/pieces/FormRow.vue'
import { plural } from '@/text/numbers'

import type { Draft } from './draft'
import type { Test } from './useTest'
import { testLines } from './words'

const { test, draft, connect } = defineProps<{ test: Test; draft: Draft; connect?: boolean }>()
const emit = defineEmits<{ accept: []; connect: [] }>()

const { permille, result, trust, error } = test

const lines = computed(() => {
  const at = result.value ? 4 : trust.value ? 0 : Math.floor(permille.value / 250)
  const all = testLines(draft).map((text, i) => ({ text, done: i < at, i }))
  // A line without words of its own stands for the next one's step.
  const reached = all.filter((l) => l.text && (l.i <= at || !all[l.i - 1]?.text && l.i - 1 <= at))
  return reached.map((l) => {
    if (l.done) return { text: l.text, icon: 'fa-check green-orb' }
    if (trust.value) return { text: l.text, icon: 'fa-question yellow-orb' }
    return error.value
      ? { text: l.text, icon: 'fa-times red-orb' }
      : { text: l.text, icon: 'fa-circle-o-notch fa-spin' }
  })
})
const host = computed(() => trust.value?.kind === 'host_key')
</script>

<template>
  <FormRow>
    <div class="test" aria-live="polite">
      <div v-for="l in lines" :key="l.text"><i :class="`fa fa-fw ${l.icon}`" aria-hidden="true" /> {{ l.text }}</div>
      <div v-if="trust" class="trust">
        <b>{{
          host ? `First time connecting to ${draft.ssh.host}` : `${draft.s3.address} uses a certificate of its own`
        }}</b
        ><br />Its fingerprint is <span class="mono">{{ trust.fingerprint }}</span
        ><br />If you can, check that it matches there. If it ever changes, backups to it stop and you are asked again.<br />
        <input
          type="button"
          :value="host ? 'Trust This Server' : 'Trust This Certificate'"
          @click="emit('accept')"
        />
      </div>
      <p v-if="error" class="red-text">{{ error }}</p>
      <template v-if="result && connect !== undefined">
        <p v-if="connect && result.existing" class="green-text">
          Found {{ result.count ? plural(result.count, 'backup') : 'backups' }}. Their recovery key opens them.
        </p>
        <p v-else-if="connect" class="orange-text">
          Connected, but there are no backups in this folder. Check the folder, or start new ones there.
        </p>
        <p v-else-if="result.existing" class="orange-text">
          There are backups here already. Choose another folder, or
          <a href="#" role="button" @click.prevent="emit('connect')">connect to them</a> with their recovery key.
        </p>
        <p v-else class="green-text">Connected. The folder is empty, so new backups start here.</p>
      </template>
    </div>
  </FormRow>
</template>

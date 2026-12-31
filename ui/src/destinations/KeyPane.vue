<script setup lang="ts">
import { computed, ref } from 'vue'

import { useAction } from '@/actions'
import type { DestinationKind } from '@/api/types'
import { open } from '@/dialogs'
import RecoverySheet from '@/dialogs/RecoverySheet.vue'
import CopyButton from '@/pieces/CopyButton.vue'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import TitleBar from '@/pieces/TitleBar.vue'

// The new recovery key, and the owner's word that it is saved.
const { id, name, kind, recoveryKey, confirm, verb = 'Add Destination' } = defineProps<{
  id: string
  name: string
  kind: DestinationKind
  recoveryKey: string
  confirm: (passphrase?: string) => Promise<unknown>
  verb?: string
}>()

const LENGTH = 20
const mode = ref<'make' | 'own'>('make')
const pass = ref('')
const again = ref('')
const saved = ref(false)

const wrong = computed(() => {
  if (pass.value && pass.value.length < LENGTH) return `${LENGTH - pass.value.length} more characters needed`
  return again.value && again.value !== pass.value ? "The two aren't the same" : ''
})
const ready = computed(
  () => saved.value && (mode.value === 'make' || (pass.value.length >= LENGTH && pass.value === again.value)),
)
const { busy, error, run } = useAction()
const add = () => run(() => confirm(mode.value === 'own' ? pass.value : undefined))
</script>

<template>
  <TitleBar icon="key" text="Recovery Key" />
  <FormRow v-slot="{ id: field }" label="Recovery key">
    <select :id="field" v-model="mode">
      <option value="make">Make one for me</option>
      <option value="own">Use my own passphrase</option>
    </select>
  </FormRow>
  <FormRow v-if="mode === 'make'">
    <pre class="key big">{{ recoveryKey }}</pre>
    <span class="buttons-spaced">
      <CopyButton :text="recoveryKey" />
      <input type="button" value="Print Recovery Sheet" @click="open(RecoverySheet, { id, name })" />
    </span>
  </FormRow>
  <template v-else>
    <FormRow v-slot="{ id: field }" label="Passphrase">
      <input :id="field" v-model="pass" type="password" autocomplete="new-password" />
      <HintText :text="`At least ${LENGTH} characters`" />
    </FormRow>
    <FormRow v-slot="{ id: field }" label="Again">
      <input :id="field" v-model="again" type="password" autocomplete="new-password" />
      <HintText v-if="wrong" warn :text="wrong" />
    </FormRow>
  </template>
  <FormRow>
    <span class="orange-text"><b>Without this key nobody can read these backups, not even you.</b></span>
    <span
      >Everything is encrypted with it before it leaves this server, and nobody can get it back for you. If this server
      is lost, you need the key and {{ kind === 'disk' ? 'the disk itself' : `the login to ${name}` }} to get your files
      back. Print it or put it in a password manager, not only on this server.</span
    >
    <label class="tick"
      ><input v-model="saved" type="checkbox" /> I have saved this key somewhere other than this server</label
    >
  </FormRow>
  <FormRow>
    <span v-if="error" class="red-text" role="alert">{{ error }}</span>
    <input type="button" :value="verb" :disabled="busy || !ready" @click="add" />
  </FormRow>
</template>

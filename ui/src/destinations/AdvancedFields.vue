<script setup lang="ts">
import FormRow from '@/pieces/FormRow.vue'
import TitleBar from '@/pieces/TitleBar.vue'

import type { Draft } from './draft'
import { optionExample } from './words'

const d = defineModel<Draft>({ required: true })
const packs = [8, 16, 32, 64, 128]
</script>

<template>
  <TitleBar icon="sliders" text="Advanced" />
  <FormRow
    v-slot="{ id }"
    label="Pack size"
    help="restic groups what it stores into files of about this size. Larger ones mean fewer files, which suits S3 storage and servers over SSH, and need more temporary space during a run. Smaller ones suit a slow connection. A change applies to what is stored from then on."
  >
    <select :id="id" v-model.number="d.pack_size">
      <option v-for="p in packs" :key="p" :value="p">{{ p }} MiB{{ p === 32 ? ', the usual' : '' }}</option>
    </select>
  </FormRow>
  <FormRow
    v-slot="{ id }"
    label="Compression"
    help="Maximum makes the smallest backups and is slower. Off saves work on films and photos, which are compressed already."
  >
    <select :id="id" v-model="d.compression">
      <option value="auto">Automatic</option>
      <option value="max">Maximum</option>
      <option value="off">Off</option>
    </select>
  </FormRow>
  <FormRow
    v-slot="{ id }"
    label="Extra options for restic"
    help="Added to every restic command run at this destination, for what this page doesn't offer. The test runs with them, so a mistake shows there first."
  >
    <input
      :id="id"
      v-model="d.extra_options"
      type="text"
      class="mono"
      :placeholder="optionExample[d.kind]"
      autocomplete="off"
      spellcheck="false"
    />
  </FormRow>
</template>

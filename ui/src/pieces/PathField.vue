<script setup lang="ts">
import { onMounted, onUnmounted, provide, reactive, ref } from 'vue'

import { api, must } from '@/api/client'
import type { Folder, PickFor } from '@/api/types'

import TreeBranch from './TreeBranch.vue'
import { treeKey } from './tree'

// A folder typed, or picked from the tree that opens below the field.
const { purpose, id, labelledby } = defineProps<{
  purpose: PickFor
  id?: string
  labelledby?: string
  placeholder?: string
}>()
const path = defineModel<string>({ required: true })
const emit = defineEmits<{ enter: [] }>()

const root = ref<HTMLElement | null>(null)
const field = ref<HTMLInputElement | null>(null)
const opened = ref(false)
const folders = reactive(new Map<string, Folder[] | null>())

async function load(at: string) {
  if (folders.has(at)) return
  folders.set(at, null)
  try {
    const query = { path: at, for: purpose }
    folders.set(at, must(await api.GET('/v1/folders', { params: { query } })).folders)
  } catch {
    folders.set(at, [])
  }
}
provide(treeKey, { folders, load, path, pick: (p) => (path.value = p) })

function open() {
  if (!opened.value) folders.clear()
  opened.value = true
}
function outside(e: Event) {
  if (e.target instanceof Node && !root.value?.contains(e.target)) opened.value = false
}
function shut(e: KeyboardEvent) {
  if (!opened.value) return
  e.stopPropagation()
  field.value?.focus()
  opened.value = false
}
onMounted(() => {
  document.addEventListener('pointerdown', outside)
  document.addEventListener('focusin', outside)
})
onUnmounted(() => {
  document.removeEventListener('pointerdown', outside)
  document.removeEventListener('focusin', outside)
})
</script>

<template>
  <span ref="root" class="path" @keydown.esc="shut">
    <input
      :id="id"
      ref="field"
      v-model="path"
      type="text"
      :placeholder="placeholder"
      :aria-labelledby="labelledby"
      autocomplete="off"
      spellcheck="false"
      @focus="open"
      @click="open"
      @keydown.enter.prevent="((opened = false), emit('enter'))"
    />
    <span v-if="opened" class="fileTree"><TreeBranch at="/mnt" /></span>
  </span>
</template>

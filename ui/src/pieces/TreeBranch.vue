<script setup lang="ts">
import { computed, inject, onMounted } from 'vue'

import { treeKey } from './tree'

const { at } = defineProps<{ at: string }>()
const tree = inject(treeKey)!
onMounted(() => tree.load(at))

const folders = computed(() => tree.folders.get(at))
const typed = computed(() => tree.path.value.replace(/\/+$/, ''))
const isOpen = (p: string) => typed.value === p || typed.value.startsWith(`${p}/`)
</script>

<template>
  <ul v-if="folders === null" class="jqueryFileTree">
    <li class="grey-text"><i class="fa fa-circle-o-notch fa-spin fa-fw" aria-hidden="true" />Loading</li>
  </ul>
  <ul v-else-if="folders?.length" class="jqueryFileTree">
    <li v-for="f in folders" :key="f.path">
      <i :class="`fa fa-fw fa-${isOpen(f.path) ? 'folder-open-o' : 'folder-o'}`" aria-hidden="true" /><a
        href="#"
        :class="{ 'grey-text': !f.pickable && f.reason !== 'choose_deeper' }"
        :title="f.text"
        @click.prevent="tree.pick(f.path)"
        >{{ f.name }}</a
      >
      <TreeBranch v-if="isOpen(f.path)" :at="f.path" />
    </li>
  </ul>
</template>

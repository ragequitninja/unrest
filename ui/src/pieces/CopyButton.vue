<script setup lang="ts">
import { ref } from 'vue'

import { copyText } from '@/clipboard'

const { text, link = false } = defineProps<{ text: string; link?: boolean }>()
const word = ref('Copy')

async function copy() {
  word.value = (await copyText(text)) ? 'Copied' : 'Select it and copy it'
  setTimeout(() => (word.value = 'Copy'), 3000)
}
</script>

<template>
  <a v-if="link" href="#" role="button" @click.prevent="copy">{{ word }}</a>
  <input v-else type="button" :value="word" @click="copy" />
</template>

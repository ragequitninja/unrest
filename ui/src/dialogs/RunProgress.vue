<script setup lang="ts">
import { computed, watch } from 'vue'

import { close, open } from '@/dialogs'
import ProgressText from '@/overview/ProgressText.vue'
import DialogBox from '@/pieces/DialogBox.vue'
import { running } from '@/store'
import { runningTitle } from '@/text/runs'

import RunSteps from './RunSteps.vue'
import StopRun from './StopRun.vue'

const { id } = defineProps<{ id: string }>()
const r = computed(() => (running.value?.id === id ? running.value : undefined))
watch(r, (now) => now || close())
</script>

<template>
  <DialogBox v-if="r" :title="runningTitle(r)">
    <ProgressText :run="r" />
    <RunSteps v-if="r.steps?.length" :steps="r.steps" />
    <template #buttons>
      <button type="button" @click="open(StopRun, { id })">Stop</button>
      <button type="button" @click="close">Hide</button>
    </template>
  </DialogBox>
</template>

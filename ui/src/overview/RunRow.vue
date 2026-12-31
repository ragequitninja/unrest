<script setup lang="ts">
import type { Run } from '@/api/types'
import { open } from '@/dialogs'
import RunProgress from '@/dialogs/RunProgress.vue'
import StopRun from '@/dialogs/StopRun.vue'
import OpsRow from '@/pieces/OpsRow.vue'
import OpsTable from '@/pieces/OpsTable.vue'
import StateOrb from '@/pieces/StateOrb.vue'
import { runningText, runningTitle } from '@/text/runs'

import ProgressText from './ProgressText.vue'

defineProps<{ run: Run }>()
</script>

<template>
  <OpsTable>
    <OpsRow>
      <template #state>
        <StateOrb tone="running" /><b>{{ runningTitle(run) }}</b
        ><br /><span class="after-orb">{{ runningText(run) }}</span>
      </template>
      <template #buttons>
        <input type="button" value="Stop" @click="open(StopRun, { id: run.id })" />
        <input v-if="run.steps?.length" type="button" value="Details" @click="open(RunProgress, { id: run.id })" />
      </template>
      <ProgressText :run="run" />
    </OpsRow>
  </OpsTable>
</template>

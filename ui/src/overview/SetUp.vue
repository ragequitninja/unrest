<script setup lang="ts">
import { computed } from 'vue'
import { useRouter } from 'vue-router'

import DataFolderForm from '@/settings/DataFolderForm.vue'
import OpsRow from '@/pieces/OpsRow.vue'
import OpsTable from '@/pieces/OpsTable.vue'
import StateOrb from '@/pieces/StateOrb.vue'
import TitleBar from '@/pieces/TitleBar.vue'
import { arrayUp, cantAdd, destinations, noFolder } from '@/store'
import { list } from '@/text/numbers'

const router = useRouter()
const confirmed = computed(() => destinations.value.filter((d) => d.state !== 'not_confirmed'))
</script>

<template>
  <div>
    <TitleBar icon="life-ring" text="Set Up Backups" />
    <p v-if="!arrayUp" class="lead">The array is stopped. Start it to set up backups.</p>
    <p v-else-if="noFolder" class="lead">Choose a data folder below first. No pool or disk has a system share to suggest one in.</p>
    <OpsTable>
      <OpsRow>
        <template #state>
          <StateOrb :tone="confirmed.length ? 'on' : 'off'" /><b>1. Where backups go</b
          ><template v-if="destinations.length"
            ><br /><span class="after-orb">{{ list(destinations.map((d) => d.name)) }}</span></template
          >
        </template>
        <template #buttons>
          <input
            type="button"
            value="Add Destination"
            :disabled="!!cantAdd"
            @click="router.push({ name: 'add-destination' })"
          />
        </template>
      </OpsRow>
      <OpsRow>
        <template #state><StateOrb tone="off" /><b>2. What to back up, and when</b></template>
        <template #buttons>
          <input
            type="button"
            value="Add Backup Job"
            :disabled="!confirmed.length || noFolder"
            @click="router.push({ name: 'backup', params: { id: 'new' } })"
          />
        </template>
      </OpsRow>
      <OpsRow>
        <template #state><StateOrb tone="off" /><b>3. A second place</b>, if you want one</template>
        <template #buttons>
          <input
            type="button"
            value="Add Copy Job"
            :disabled="confirmed.length < 2 || noFolder"
            @click="router.push({ name: 'copy', params: { id: 'new' } })"
          />
        </template>
      </OpsRow>
    </OpsTable>

    <DataFolderForm />

    <TitleBar icon="plug" text="Already Have Backups" />
    <OpsTable>
      <OpsRow>
        <template #state>Made before a reinstall, or by another server</template>
        <template #buttons>
          <input
            type="button"
            value="Connect"
            :disabled="!!cantAdd"
            @click="router.push({ name: 'connect-destination' })"
          />
        </template>
      </OpsRow>
    </OpsTable>
  </div>
</template>

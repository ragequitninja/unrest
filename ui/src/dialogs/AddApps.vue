<script setup lang="ts">
import { computed, ref } from 'vue'

import { appSize } from '@/backups/job'
import { close } from '@/dialogs'
import AppTile from '@/pieces/AppTile.vue'
import DialogBox from '@/pieces/DialogBox.vue'
import { apps, backupOf, isVm, stackText } from '@/store'
import { list, size } from '@/text/numbers'

const { have, self, vm, add } = defineProps<{ have: string[]; self?: string; vm?: boolean; add: (ids: string[]) => void }>()
const kind = computed(() => apps.value.filter((a) => a.installed && isVm(a.id) === !!vm))
const rest = computed(() => kind.value.filter((a) => !have.includes(a.id)))
const holding = (ids: string[]) =>
  ids.filter((id) => id !== self).flatMap((id) => backupOf(id)?.name ?? [])
const picked = ref<string[]>([])

function done() {
  add(picked.value)
  close()
}
</script>

<template>
  <DialogBox :title="vm ? 'Add Virtual Machines' : 'Add Containers'">
    <table v-if="rest.length" class="unraid">
      <tbody>
        <tr v-for="a in rest" :key="a.id">
          <td>
            <label class="tick"
              ><input v-model="picked" type="checkbox" :value="a.id" /> <AppTile :id="a.id" :name="a.name" />{{ a.name
              }}<span v-if="stackText(a.id)" class="grey-text">{{ ' ' }}{{ stackText(a.id) }}</span></label
            >
          </td>
          <td>
            <span v-if="holding(a.backup_ids).length" class="grey-text">Already in {{ list(holding(a.backup_ids)) }}</span
            ><span v-else class="orange-text">Not in any backup</span>
          </td>
          <td class="end">{{ size(appSize(a).size) }}</td>
        </tr>
      </tbody>
    </table>
    <p v-else>
      {{ kind.length ? 'All of them are in this backup job.' : `This server has no ${vm ? 'virtual machines' : 'containers'}.` }}
    </p>
    <template #buttons>
      <button v-if="rest.length" type="button" :disabled="!picked.length" @click="done">Add</button>
      <button type="button" @click="close">Cancel</button>
    </template>
  </DialogBox>
</template>

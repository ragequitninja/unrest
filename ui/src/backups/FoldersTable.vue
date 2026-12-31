<script setup lang="ts">
import type { BackupFolder } from '@/api/types'
import ListTable from '@/pieces/ListTable.vue'
import { arrayUp } from '@/store'
import { list, plural, size } from '@/text/numbers'

defineProps<{ folders: BackupFolder[]; measuring: boolean }>()
const emit = defineEmits<{ remove: [path: string] }>()

const LARGE = 5e12
const columns = [
  { title: 'Folder', width: '27%' },
  { title: '', width: '33%' },
  { title: 'Files', width: '20%' },
  { title: 'Size', width: '11%' },
  { title: '', width: '9%', end: true },
]
// A share on one pool or disk is named by that path too.
const place = (p: string) => p.split('/')[2]
</script>

<template>
  <ListTable class="parts" :columns="columns" :empty="folders.length ? '' : 'No shares or folders in this backup job.'">
    <tr v-for="f in folders" :key="f.path">
      <td :title="f.path">
        <i :class="`fa fa-${f.kind === 'share' ? 'share-alt' : 'folder-o'} kind`" aria-hidden="true" /><span class="mono">{{
          f.path
        }}</span>
      </td>
      <td class="wrap">
        <span v-if="f.missing" class="orange-text">It isn't there now</span>
        <template v-else>
          <span v-if="f.apps?.length" class="grey-text"
            >{{ list(f.apps) }} {{ f.apps.length > 1 ? 'write' : 'writes' }} here. Read while running
          </span>
          <span v-if="(f.size ?? 0) > LARGE" class="orange-text">Very large </span>
          <span v-if="f.machines?.length && arrayUp" class="orange-text"
            >{{ list(f.machines) }} {{ f.machines.length > 1 ? 'are' : 'is' }} running:
            {{ f.machines.length > 1 ? 'their' : 'its' }} disks change while they are read. Add
            {{ f.machines.length > 1 ? 'them' : 'it' }} above instead
          </span>
          <span v-if="f.part_of_share" class="grey-text">Only what is on {{ place(f.path) }}</span>
        </template>
      </td>
      <td>{{ arrayUp && f.files !== undefined ? plural(f.files, 'file') : '' }}</td>
      <td>
        <template v-if="arrayUp">{{ f.size === undefined ? (measuring ? 'Measuring' : '') : size(f.size) }}</template>
      </td>
      <td class="end"><a href="#" role="button" @click.prevent="emit('remove', f.path)">Remove</a></td>
    </tr>
  </ListTable>
</template>

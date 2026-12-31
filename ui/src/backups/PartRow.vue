<script setup lang="ts">
import type { AppPart } from '@/api/types'
import { arrayUp } from '@/store'
import { size } from '@/text/numbers'

import { canSkip } from './job'
import type { Held } from './parts'

// covered is the job that backs up what is written to a share, or ''.
defineProps<{ held: Held; covered: string; skipped: boolean }>()
const emit = defineEmits<{ add: [path: string]; skip: [path: string] }>()

const icons: Record<AppPart['kind'], string> = {
  template: 'file-text-o',
  project: 'file-text-o',
  folder: 'folder-o',
  volume: 'database',
  files: 'share-alt',
  reads: 'eye',
  disk: 'hdd-o',
  nvram: 'microchip',
  tpm: 'lock',
  unsupported: 'ban',
}
const what: Record<AppPart['kind'], string> = {
  template: 'its template: image, ports, paths and variables',
  project: 'its compose files',
  folder: 'its own data',
  volume: 'a Docker volume',
  files: 'a share it writes to',
  reads: 'only read, so nothing of its own is there',
  disk: 'its disk',
  nvram: 'its boot settings',
  tpm: 'its keys, which BitLocker may need',
  unsupported: '',
}
const shareOf = (p: AppPart) => (p.share ? `/mnt/user/${p.share.replace(/^\/mnt\/user\//, '')}` : p.path!)
</script>

<template>
  <tr class="part">
    <td colspan="3" :title="held.name">
      <i :class="`fa fa-${icons[held.kind]} kind`" aria-hidden="true" /><span class="mono">{{ held.name }}</span>
      {{ ' ' }}<span class="grey-text"
        >{{ held.part.reason || held.shared || what[held.kind]
        }}<template v-if="held.inside">, <span class="mono">{{ held.inside }}</span> inside it</template></span
      >
    </td>
    <td v-if="held.shared" colspan="2">
      <span class="grey-text">{{ skipped ? 'Left out' : 'Counted once' }}</span>
    </td>
    <template v-else-if="held.kind === 'files'">
      <td v-if="covered" colspan="2">{{ covered }}</td>
      <template v-else>
        <td><span class="orange-text">Not backed up</span></td>
        <td class="end"><a href="#" role="button" @click.prevent="emit('add', shareOf(held.part))">Add it</a></td>
      </template>
    </template>
    <td v-else-if="held.kind === 'reads'" colspan="2"><span class="grey-text">Not needed</span></td>
    <td v-else-if="held.kind === 'unsupported'" colspan="2"><span class="orange-text">Not backed up</span></td>
    <template v-else>
      <td>
        <span v-if="skipped" class="grey-text">Left out</span
        ><template v-else>{{ arrayUp && held.part.size !== undefined ? size(held.part.size) : '' }}</template>
      </td>
      <td class="end">
        <a v-if="canSkip(held.part)" href="#" role="button" @click.prevent="emit('skip', held.part.path!)">{{
          skipped ? 'Back up' : 'Leave out'
        }}</a>
      </td>
    </template>
  </tr>
</template>

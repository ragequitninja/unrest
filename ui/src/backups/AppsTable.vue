<script setup lang="ts">
import { computed, ref } from 'vue'

import type { App, AppPart, BackupAppInput } from '@/api/types'
import AppTile from '@/pieces/AppTile.vue'
import ListTable from '@/pieces/ListTable.vue'
import { appName, appOf, arrayUp, backups, isStack, stackText, vms } from '@/store'
import { list, size } from '@/text/numbers'

import { appSize, comesText, within } from './job'
import PartRow from './PartRow.vue'
import { aboutBox, boxes, commandNote, loose, withCommand } from './parts'

// folders are those in the job being edited, which has the id self. vm has it
// show virtual machines in place of containers.
const { folders, self, vm } = defineProps<{ folders: string[]; self?: string; vm?: boolean }>()
const apps = defineModel<BackupAppInput[]>({ required: true })
const emit = defineEmits<{ add: [path: string] }>()

const columns = [
  { title: vm ? 'Virtual machine' : 'Container', width: '27%' },
  { title: 'What comes with it', width: '33%' },
  { title: 'During its backup', width: '20%' },
  { title: 'Size', width: '11%' },
  { title: '', width: '9%', end: true },
]

const opened = ref(new Set<string>())
const flip = (id: string) => void (opened.value.delete(id) || opened.value.add(id))

const rows = computed(() => apps.value.map((a) => ({ a, app: appOf(a.id), name: appName(a.id) })))

// covered says which job backs up what an app writes to a share, or ''.
function covered(p: AppPart): string {
  if (!p.path) return ''
  if (folders.some((f) => within(p.path!, f))) return 'In this job'
  const other = backups.value.find((b) => b.id !== self && b.folders.some((f) => within(p.path!, f.path)))
  return other ? `In ${other.name}` : ''
}
const lost = (app?: App) => [
  ...new Set(app?.parts.filter((p) => p.kind === 'files' && !covered(p)).map((p) => p.share ?? p.label)),
]

const skipped = (a: BackupAppInput, p: AppPart) => !!p.path && !!a.skip?.includes(p.path)
function skip(a: BackupAppInput, path: string) {
  const now = a.skip ?? []
  a.skip = now.includes(path) ? now.filter((x) => x !== path) : [...now, path].sort()
  if (!a.skip.length) delete a.skip
}

function setCommand(a: BackupAppInput, name: string, e: Event) {
  const now = withCommand(a.commands, name, (e.target as HTMLInputElement).value)
  if (now) a.commands = now
  else delete a.commands
}
const missing = computed(() =>
  vm ? (vms.value.state === 'on' ? "It isn't on this server now" : "The VM manager isn't running") : "Docker doesn't have it now",
)
const remove = (a: BackupAppInput) => (apps.value = apps.value.filter((x) => x !== a))
</script>

<template>
  <ListTable class="parts" :columns="columns" :empty="apps.length ? '' : `No ${vm ? 'virtual machines' : 'containers'} in this backup job.`">
    <template v-for="{ a, app, name } in rows" :key="a.id">
      <tr class="top">
        <td>
          <a
            href="#"
            class="none"
            role="button"
            title="What it brings"
            :aria-expanded="opened.has(a.id)"
            :aria-label="`What ${name} brings`"
            @click.prevent="flip(a.id)"
            ><i :class="`fa fa-${opened.has(a.id) ? 'caret-down' : 'caret-right'} fold`" aria-hidden="true" /></a
          ><AppTile :id="a.id" :name="name" />{{ name
          }}<span v-if="stackText(a.id)" class="grey-text">{{ ' ' }}{{ stackText(a.id) }}</span>
        </td>
        <td>
          <template v-if="app"
            >{{ comesText(app, a.skip)
            }}<span v-if="lost(app).length" class="orange-text">
              · {{ list(lost(app)) }} {{ lost(app).length > 1 ? "aren't" : "isn't" }} in any backup</span
            ></template
          >
          <span v-else-if="arrayUp" class="orange-text">{{ missing }}</span>
        </td>
        <td>
          <select v-model="a.mode" :aria-label="`During the backup of ${name}`">
            <option value="stop">{{ vm ? 'Shut down' : isStack(a.id) ? 'Stop the whole stack' : 'Stop while backing up' }}</option>
            <template v-if="vm">
              <option value="pause">Pause</option>
              <option value="snapshot">Snapshot, keep running</option>
            </template>
            <option v-else value="keep">Keep running</option>
          </select>
        </td>
        <td>{{ arrayUp && app ? size(appSize(app, a.skip).size) : '' }}</td>
        <td class="end"><a href="#" role="button" @click.prevent="remove(a)">Remove</a></td>
      </tr>
      <template v-if="opened.has(a.id)">
        <PartRow
          v-for="(h, i) in loose(app)"
          :key="`${a.id} ${i}`"
          :class="{ first: isStack(a.id) }"
          :held="h"
          :covered="covered(h.part)"
          :skipped="skipped(a, h.part)"
          @add="emit('add', $event)"
          @skip="skip(a, $event)"
        />
        <template v-for="box in vm ? [] : boxes(app, a)" :key="`${a.id} ${box.name}`">
          <tr v-if="isStack(a.id)" class="part each">
            <td colspan="5">
              <i class="fa fa-cube kind" aria-hidden="true" />{{ box.name || 'The first container' }}
              {{ ' ' }}<span class="grey-text">{{ aboutBox(box) }}</span>
            </td>
          </tr>
          <PartRow
            v-for="(h, i) in box.parts"
            :key="i"
            class="in"
            :held="h"
            :covered="covered(h.part)"
            :skipped="skipped(a, h.part)"
            @add="emit('add', $event)"
            @skip="skip(a, $event)"
          />
          <tr :class="['part opts', { in: isStack(a.id) }]">
            <td colspan="5">
              <div>
                <label :for="`cmd ${a.id} ${box.name}`">Run in it first</label
                ><input
                  :id="`cmd ${a.id} ${box.name}`"
                  type="text"
                  maxlength="2000"
                  :value="a.commands?.[box.name]"
                  placeholder="A command, such as a database dump"
                  :aria-label="`Run in ${box.name} first`"
                  autocomplete="off"
                  spellcheck="false"
                  @input="setCommand(a, box.name, $event)"
                />
                <template v-if="a.commands?.[box.name]"
                  ><span /><span class="note" :class="{ 'orange-text': box.gone }">{{
                    commandNote(box, a, isStack(a.id))
                  }}</span></template
                >
              </div>
            </td>
          </tr>
        </template>
      </template>
    </template>
  </ListTable>
</template>

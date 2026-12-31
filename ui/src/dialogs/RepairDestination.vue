<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'

import { api, must } from '@/api/client'
import AskBox from '@/pieces/AskBox.vue'
import ChoiceOption from '@/pieces/ChoiceOption.vue'
import { destinationOf, load, status } from '@/store'
import { plural } from '@/text/numbers'

import { toOverview } from './go'

const { id } = defineProps<{ id: string }>()
const d = computed(() => destinationOf(id))
const found = computed(() => status.value?.attention.find((a) => a.kind === 'damage_found' && a.subject.id === id))
const source = computed(() => destinationOf(found.value?.repair_from))
const how = ref<'copy' | 'drop'>('drop')
watch(source, (now) => (how.value = now ? 'copy' : 'drop'), { immediate: true })

const files = ref<number>()
const empty = ref(0)
const dropEmpty = ref(false)
onMounted(async () => {
  const run = found.value?.run_id
  if (!run) return
  try {
    const check = must(await api.GET('/v1/activity/{id}', { params: { path: { id: run } } }))
    files.value = check.damaged_files.length
    empty.value = check.repair_empty ?? 0
  } catch {
    // The choice is explained without the count.
  }
})
const lost = computed(() =>
  files.value
    ? `${plural(files.value, 'file')} ${files.value === 1 ? 'disappears' : 'disappear'} from the backups that hold ${files.value === 1 ? 'it' : 'them'} damaged. Everything else can still be restored.`
    : 'What is damaged disappears from the backups that hold it. Everything else can still be restored.',
)

const emptyText = computed(() => {
  const them = empty.value === 1 ? 'it' : 'them'
  const go = empty.value === 1 ? 'It goes' : 'They go'
  return `The last repair stopped over ${them}. ${go} for good, and can't be got back. Unless you tick this, a repair that would remove ${them} stops again.`
})

async function repair() {
  const body = {
    ...(how.value === 'copy' && source.value ? { from_id: source.value.id } : {}),
    ...(dropEmpty.value ? { drop_empty: true } : {}),
  }
  must(await api.POST('/v1/destinations/{id}/repair', { params: { path: { id } }, body }))
  await load('runs')
  toOverview()
}
</script>

<template>
  <AskBox :title="`Repair ${d?.name}?`" confirm="Repair" :action="repair">
    <div class="choices">
      <ChoiceOption
        v-if="source"
        v-model="how"
        name="repair"
        value="copy"
        :title="`From ${source.name}`"
        :help="
          source.kind === 'disk'
            ? 'It holds the same backups.'
            : 'It holds the same backups. What is damaged is downloaded from there.'
        "
      />
      <ChoiceOption v-model="how" name="repair" value="drop" title="Drop what is damaged" :help="lost" />
      <label v-if="empty" class="choice">
        <input v-model="dropEmpty" type="checkbox" />
        <span
          ><b>Also remove {{ plural(empty, 'backup') }} that nothing can be read from</b><br />{{ emptyText }}</span
        >
      </label>
    </div>
  </AskBox>
</template>

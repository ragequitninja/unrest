import { computed, onMounted, onUnmounted, ref, watch } from 'vue'

import { api, link, message, must } from './api/client'
import type {
  App,
  Backup,
  Copy,
  Destination,
  Docker,
  Places,
  Run,
  RunProgressed,
  Settings,
  Status,
} from './api/types'
import { live, onEvent, onReconnect } from './events'
import { setZone } from './text/dates'
import { copyName as nameCopy } from './text/jobs'

// What every tab reads, loaded once and kept current by the daemon's events.

export const status = ref<Status | null>(null)
export const settings = ref<Settings | null>(null)
export const destinations = ref<Destination[]>([])
export const backups = ref<Backup[]>([])
export const copies = ref<Copy[]>([])
export const docker = ref<Docker>({ state: 'on' })
// vms is the VM manager, whose machines are among apps.
export const vms = ref<Docker>({ state: 'on' })
export const apps = ref<App[]>([])
export const places = ref<Places | null>(null)
// runs are the run going, then the queue in the order it runs.
export const runs = ref<Run[]>([])
export const running = computed(() => runs.value.find((r) => r.state === 'running'))
export const queue = computed(() => runs.value.filter((r) => r.state === 'queued'))
// lastRun is the run that changed last, for lists of finished runs to follow.
export const lastRun = ref<Run>()
export const loaded = ref(false)
export const error = ref('')

export const arrayUp = computed(() => status.value?.array.state === 'started')
// lost is while the settings file can't be read. Every list is empty then and the
// settings are only defaults, so it ends once all has been loaded again.
export const lost = ref(false)
const unreadable = () => !!status.value?.attention.some((a) => a.kind === 'settings_unreadable')
// Nothing can be added until there is a folder to keep the history in.
export const noFolder = computed(() => arrayUp.value && !lost.value && !status.value?.data_folder.path)
export const cantAdd = computed(() =>
  !arrayUp.value ? 'Start the array first' : noFolder.value ? 'Choose a data folder under Settings first' : undefined,
)
export const paused = computed(() => status.value?.paused ?? false)

export const destinationOf = (id?: string) => destinations.value.find((d) => d.id === id)
export const backupOf = (id?: string) => backups.value.find((b) => b.id === id)
export const copyOf = (id?: string) => copies.value.find((c) => c.id === id)
export const isVm = (id: string) => id.startsWith('vm:')
export const isStack = (id: string) => !/^(container|vm):/.test(id)
export const appOf = (id: string) => apps.value.find((a) => a.id === id)
export const appName = (id: string) => appOf(id)?.name ?? id.replace(/^(container|vm):/, '')
// stackText: "stack of 4", or nothing for what isn't a stack.
export function stackText(id: string): string {
  if (!isStack(id)) return ''
  const n = appOf(id)?.containers.length
  return n ? `stack of ${n}` : 'stack'
}
export const destName = (id?: string) => destinationOf(id)?.name ?? 'nowhere'
export const copyName = (c: Copy) => nameCopy(c, destName)
export const isQueued = (job: string) => queue.value.some((r) => r.job_id === job)

function setStatus(s: Status) {
  setZone(s.time_zone)
  status.value = s
  if (unreadable()) lost.value = true
}

const fetches = {
  status: async () => setStatus(must(await api.GET('/v1/status'))),
  settings: async () => void (settings.value = must(await api.GET('/v1/settings'))),
  destinations: async () => void (destinations.value = must(await api.GET('/v1/destinations')).destinations),
  backups: async () => void (backups.value = must(await api.GET('/v1/backups')).backups),
  copies: async () => void (copies.value = must(await api.GET('/v1/copies')).copies),
  apps: async () => {
    const answer = must(await api.GET('/v1/apps'))
    docker.value = answer.docker
    vms.value = answer.vms
    apps.value = answer.apps
  },
  places: async () => void (places.value = must(await api.GET('/v1/folders/places'))),
  runs: async () => void (runs.value = must(await api.GET('/v1/runs')).runs),
}
type Part = keyof typeof fetches

export async function load(...parts: Part[]) {
  const done = await Promise.allSettled(parts.map((p) => fetches[p]()))
  const failed = done.find((r) => r.status === 'rejected')
  error.value = failed ? message(failed.reason) : ''
  return !failed
}

export async function loadAll() {
  if (!(await load(...(Object.keys(fetches) as Part[])))) return
  loaded.value = true
  lost.value = unreadable()
}

// Several events in a row load a list once.
const pending = new Set<Part>()
let timer: ReturnType<typeof setTimeout> | undefined
function soon(part: Part) {
  pending.add(part)
  timer ??= setTimeout(() => {
    const parts = [...pending]
    pending.clear()
    timer = undefined
    void load(...parts)
  }, 250)
}

// A run that changed takes its place in runs, or leaves them once it neither
// runs nor waits its turn. Its live numbers come in their own event.
export function patchRun(r: Run) {
  lastRun.value = r
  const old = runs.value.find((x) => x.id === r.id)
  if (r.state !== 'running' && r.state !== 'queued') runs.value = runs.value.filter((x) => x.id !== r.id)
  else if (old) runs.value = runs.value.map((x) => (x === old ? { ...r, progress: r.progress ?? old.progress } : x))
  else runs.value = [...runs.value, r]
}

const LOST = 5000
const QUIET = 60_000

// connect loads everything and follows the events. While they don't arrive the
// page asks every few seconds, and otherwise now and then, for one that got lost.
export function connect() {
  onMounted(loadAll)
  onReconnect(loadAll)

  onEvent((e) => {
    switch (e.type) {
      case 'state': {
        const before = [status.value?.array.state, lost.value]
        setStatus(e.payload as Status)
        if (before[0] !== status.value?.array.state || before[1] !== unreadable()) void loadAll()
        break
      }
      case 'settings.changed':
        settings.value = e.payload as Settings
        break
      case 'destination.changed':
      case 'destination.removed':
        soon('destinations')
        break
      case 'job.changed':
      case 'job.removed':
        soon((e.payload as { kind: string }).kind === 'copy' ? 'copies' : 'backups')
        break
      case 'run.changed':
        patchRun(e.payload as Run)
        break
      case 'run.progress': {
        const p = e.payload as RunProgressed
        const r = runs.value.find((x) => x.id === p.id)
        if (r) r.progress = p.progress
        break
      }
      case 'apps.changed':
        soon('apps')
        break
    }
  })

  let last = Date.now()
  const tick = setInterval(() => {
    if (document.hidden || link.value === 'expired') return
    if (Date.now() - last < (live.value && link.value === 'up' && !error.value ? QUIET : LOST)) return
    last = Date.now()
    if (link.value !== 'up') void load('status')
    else void loadAll()
  }, 1000)
  onUnmounted(() => clearInterval(tick))

  watch(link, (now) => {
    if (now === 'up') void loadAll()
  })

  // A run the events lost still ends for whoever waits for it.
  watch(running, (now, before) => {
    if (!before || now?.id === before.id || lastRun.value?.id === before.id) return
    void load('backups', 'copies', 'destinations', 'status')
    api
      .GET('/v1/activity/{id}', { params: { path: { id: before.id } } })
      .then((answer) => (lastRun.value = must(answer)))
      .catch(() => {})
  })
}

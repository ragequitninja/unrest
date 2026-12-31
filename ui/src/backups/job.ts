import type { App, AppPart, Backup, BackupAppInput, BackupInput, Copy, CopyInput, KeepRule, Schedule } from '@/api/types'
import { cap, freeName, list, plural } from '@/text/numbers'
import { presets } from '@/text/jobs'

export type FullSchedule = Required<Schedule>

export interface BackupForm {
  name: string
  settings: boolean
  apps: BackupAppInput[]
  folders: string[]
  // exclude has one on each line.
  exclude: string
  destination_id: string
  schedule: FullSchedule
  keep: KeepRule
  extra_options: string
}

export interface CopyForm {
  name: string
  from_id: string
  to_id: string
  all: boolean
  backup_ids: string[]
  mode: Copy['when']['mode']
  schedule: FullSchedule
  keep: KeepRule
  extra_options: string
}

// full fills in what a schedule of another frequency would use, so changing the
// frequency on the page starts from something.
const full = (s?: Schedule, time = '03:00'): FullSchedule => ({ frequency: 'daily', every: 6, time, day: 'sunday', ...s })

function schedule(s: FullSchedule): Schedule {
  if (s.frequency === 'hourly') return { frequency: s.frequency, every: s.every }
  return s.frequency === 'weekly'
    ? { frequency: s.frequency, day: s.day, time: s.time }
    : { frequency: s.frequency, time: s.time }
}

const recommended = (preset: KeepRule['preset']): KeepRule => ({ preset, ...presets.recommended })

// newBackup is what a new job starts with: nothing to back up until the owner
// adds it.
export function newBackup(destination = ''): BackupForm {
  return {
    name: '',
    settings: false,
    apps: [],
    folders: [],
    exclude: '',
    destination_id: destination,
    schedule: full(),
    keep: recommended('recommended'),
    extra_options: '',
  }
}

export const fromBackup = (b: Backup): BackupForm => ({
  name: b.name,
  settings: b.settings,
  apps: b.apps,
  folders: b.folders.map((f) => f.path),
  exclude: b.exclude.join('\n'),
  destination_id: b.destination_id ?? '',
  schedule: full(b.schedule),
  keep: b.keep,
  extra_options: b.extra_options,
})

export const lines = (text: string) => [...new Set(text.split('\n').map((l) => l.trim()).filter(Boolean))]

export function toBackup(f: BackupForm): BackupInput {
  return {
    name: f.name.trim(),
    settings: f.settings,
    apps: f.apps.map(({ id, mode, skip, commands }) => {
      const run = Object.entries(commands ?? {}).flatMap(([c, text]) => (text.trim() ? [[c, text.trim()]] : []))
      return {
        id,
        mode,
        ...(skip?.length ? { skip } : {}),
        ...(run.length ? { commands: Object.fromEntries(run) } : {}),
      }
    }),
    folders: f.folders,
    exclude: lines(f.exclude),
    ...(f.destination_id ? { destination_id: f.destination_id } : {}),
    schedule: schedule(f.schedule),
    keep: keepOf(f.keep),
    extra_options: f.extra_options.trim(),
  }
}

// keepOf has whole numbers, whatever was typed.
const keepOf = (k: KeepRule): KeepRule => {
  const n = (v: unknown) => Math.max(0, Math.floor(Number(v) || 0))
  return { preset: k.preset, days: n(k.days), weeks: n(k.weeks), months: n(k.months), years: n(k.years) }
}

// newName is what a job goes by when it is given no name.
export function newName(f: BackupForm, taken: string[]): string {
  const folders = f.folders.map((p) => p.split('/').at(-1)!)
  const some = [
    f.settings ? 'server' : '',
    f.apps.some((a) => !a.id.startsWith('vm:')) ? 'containers' : '',
    f.apps.some((a) => a.id.startsWith('vm:')) ? 'VMs' : '',
  ].filter(Boolean)
  if (!some.length) some.push(...folders.slice(0, 3))
  const base = some.join() === 'server' ? 'server settings' : list(some).slice(0, 50)
  return freeName(cap(base || 'backup'), taken)
}

export const newCopy = (from = '', to = ''): CopyForm => ({
  name: '',
  from_id: from,
  to_id: to,
  all: true,
  backup_ids: [],
  mode: 'after',
  schedule: full(undefined, '05:00'),
  keep: recommended('same'),
  extra_options: '',
})

export const fromCopy = (c: Copy): CopyForm => ({
  name: c.name,
  from_id: c.from_id,
  to_id: c.to_id,
  all: c.all,
  backup_ids: c.backup_ids,
  mode: c.when.mode,
  schedule: full(c.when.schedule, '05:00'),
  keep: c.keep,
  extra_options: c.extra_options,
})

export const toCopy = (f: CopyForm): CopyInput => ({
  name: f.name.trim(),
  from_id: f.from_id,
  to_id: f.to_id,
  all: f.all,
  backup_ids: f.all ? [] : f.backup_ids,
  when: { mode: f.mode, ...(f.mode === 'schedule' ? { schedule: schedule(f.schedule) } : {}) },
  keep: keepOf(f.keep),
  extra_options: f.extra_options.trim(),
})

// brings is whether a part comes with its app, rather than being only shown.
export const brings = (p: AppPart) => !['files', 'reads', 'unsupported'].includes(p.kind)

export const canSkip = (p: AppPart) => ['folder', 'volume', 'disk'].includes(p.kind) && !!p.path

const included = (app: App, skip: string[] = []) =>
  app.parts.filter((p) => brings(p) && !(p.path && skip.includes(p.path)))

export function appSize(app: App | undefined, skip?: string[]): { size: number; files: number } {
  const parts = app ? included(app, skip) : []
  return {
    size: parts.reduce((n, p) => n + (p.size ?? 0), 0),
    files: parts.reduce((n, p) => n + (p.files ?? 0), 0),
  }
}

// comesText: "Template, 1 folder and 1 Docker volume, 1 left out".
export function comesText(app: App, skip: string[] = []): string {
  const has = included(app, skip)
  const count = (kind: AppPart['kind']) => has.filter((p) => p.kind === kind).length
  const out = [
    count('template') ? 'Template' : '',
    count('project') ? 'Compose files' : '',
    count('folder') ? plural(count('folder'), 'folder') : '',
    count('volume') ? plural(count('volume'), 'Docker volume') : '',
    count('disk') ? plural(count('disk'), 'disk') : '',
    count('nvram') ? 'UEFI settings' : '',
    count('tpm') ? 'TPM state' : '',
  ].filter(Boolean)
  const left = app.parts.filter((p) => canSkip(p) && skip.includes(p.path!)).length
  return `${list(out) || 'Nothing'}${left ? `, ${left} left out` : ''}`
}

export const within = (path: string, folder: string) => path === folder || path.startsWith(`${folder}/`)

export const tidyPath = (p: string) => p.trim().replace(/\/{2,}/g, '/').replace(/(.)\/$/, '$1')

// overlap is why a folder is in the job already, or ''.
export function overlap(path: string, folders: string[]): string {
  const over = folders.find((f) => within(path, f))
  if (!over) return ''
  return over === path ? 'Already in this backup job.' : `Already in this backup job, with the rest of ${over}.`
}

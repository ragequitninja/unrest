import type { Backup, Copy, Destination, KeepRule, Schedule, Snapshot } from '@/api/types'

import { isToday, runsAt, weekday } from './dates'
import { cap, list, plural } from './numbers'
import type { State } from './states'

export function scheduleText(s: Schedule): string {
  if (s.frequency === 'hourly') return (s.every ?? 1) === 1 ? 'Every hour' : `Every ${s.every} hours`
  if (s.frequency === 'weekly') return `Every ${cap(s.day ?? 'sunday')} at ${s.time ?? ''}`
  return `Every day at ${s.time ?? ''}`
}

export type Preset = Exclude<KeepRule['preset'], 'custom' | 'same'>

// The presets' numbers, as the daemon has them.
export const presets: Record<Preset, Omit<KeepRule, 'preset'>> = {
  recommended: { days: 7, weeks: 4, months: 12, years: 0 },
  fewer: { days: 7, weeks: 4, months: 3, years: 0 },
  more: { days: 14, weeks: 8, months: 24, years: 5 },
}

function span(n: number, unit: string): string {
  if (unit === 'month' && n % 12 === 0) return n === 12 ? 'a year' : `${n / 12} years`
  return plural(n, unit)
}

// keepText: "Every backup for 7 days, one a week for 4 weeks and one a month
// for a year".
export function keepText(k: Omit<KeepRule, 'preset'>): string {
  const out = [
    k.days ? `every backup for ${span(k.days, 'day')}` : '',
    k.weeks ? `one a week for ${span(k.weeks, 'week')}` : '',
    k.months ? `one a month for ${span(k.months, 'month')}` : '',
    k.years ? `one a year for ${span(k.years, 'year')}` : '',
  ].filter(Boolean)
  return out.length ? cap(list(out)) : 'Only the latest backup'
}

// keepCount is about how many backups a rule keeps at this schedule.
export function keepCount(k: KeepRule, s: Schedule): number {
  const perDay = s.frequency === 'hourly' ? 24 / (s.every ?? 1) : s.frequency === 'weekly' ? 1 / 7 : 1
  return Math.max(1, Math.round(k.days * perDay) + k.weeks + k.months + k.years)
}

// keptGroup heads the dates kept for the same reason. The first date held joins
// the group before it.
export function keptGroup(kept: Snapshot['kept'], keep?: KeepRule): string {
  switch (kept) {
    case 'latest':
    case 'every':
      return keep?.days ? `Last ${plural(keep.days, 'day')}` : 'Latest'
    case 'week':
      return 'One a week'
    case 'month':
      return 'One a month'
    case 'year':
      return 'One a year'
    case 'first':
      return ''
  }
}

// appsText: "10 containers, 2 stacks, 1 VM".
export function appsText(apps: Backup['apps']): string {
  const containers = apps.filter((a) => a.id.startsWith('container:')).length
  const machines = apps.filter((a) => a.id.startsWith('vm:')).length
  const stacks = apps.length - containers - machines
  const out = [
    containers ? plural(containers, 'container') : '',
    stacks ? plural(stacks, 'stack') : '',
    machines ? plural(machines, 'VM') : '',
  ]
  return out.filter(Boolean).join(', ')
}

// holdsText: "Server settings, 11 containers, documents and photos".
export function holdsText(b: Pick<Backup, 'settings' | 'apps' | 'folders'>): string {
  const out = [
    b.settings ? 'Server settings' : '',
    appsText(b.apps),
    list(b.folders.map((f) => f.label)),
  ].filter(Boolean)
  return out.join(', ') || 'Nothing yet'
}

type NameOf = (id: string) => string

export const copyName = (c: Pick<Copy, 'name' | 'from_id' | 'to_id'>, nameOf: NameOf) =>
  c.name || `${nameOf(c.from_id)} to ${nameOf(c.to_id)}`

export function copyRuns(c: Copy, nameOf: NameOf): string {
  if (c.when.mode === 'after') return `After each backup to ${nameOf(c.from_id)}`
  return c.when.mode === 'manual' || !c.when.schedule ? 'Only manually' : scheduleText(c.when.schedule)
}

export function copyState(c: Copy, nameOf: NameOf, arrayUp: boolean, now = new Date()): State {
  if (!arrayUp) return ['off', 'Waiting for the array']
  const waiting = plural(c.waiting, 'backup')
  switch (c.state) {
    case 'up_to_date':
      return ['on', c.up_to && !isToday(c.up_to, now) ? `Up to date with ${weekday(c.up_to, now)}` : 'Up to date']
    case 'copying':
      return ['running', 'Copying']
    case 'queued':
      return ['off', 'Waiting for its turn']
    case 'not_run':
      return ['off', 'Not run yet']
    case 'nothing_to_copy':
      return ['off', 'Nothing to copy']
    case 'waiting':
      return ['attention', `Waiting for ${nameOf(c.waiting_for ?? c.to_id)}`]
    case 'behind':
      return ['failed', c.waiting ? `${waiting} waiting` : 'The last copy failed']
    case 'not_copied':
      return ['attention', `${waiting} not copied`]
  }
}

interface Now {
  paused: boolean
  arrayUp: boolean
  queued: boolean
}

// What was due while the array is stopped runs once it starts, so only a time
// further off than a day still means something.
function due(at: string | undefined, { arrayUp }: Now, now: Date): string {
  if (!arrayUp && (!at || Date.parse(at) - now.getTime() < 864e5)) return 'When the array starts'
  return at ? runsAt(at, now) : ''
}

export function nextOfBackup(b: Backup, s: Now, now = new Date()): string {
  if (s.queued) return 'Waiting for its turn'
  if (b.not_running) return 'Not running'
  return s.paused ? 'Paused' : due(b.next_run, s, now)
}

export function nextOfCopy(c: Copy, s: Now, now = new Date()): string {
  if (s.queued) return 'Waiting for its turn'
  if (c.when.mode === 'manual') return 'Only manually'
  if (s.paused) return 'Paused'
  if (c.when.mode === 'after') return s.arrayUp ? 'After the next backup' : 'When the array starts'
  return due(c.next_run, s, now)
}

export const localPath = (d: Pick<Destination, 'disk'>) => `${d.disk?.place}/${d.disk?.folder}`

// whereText: "/mnt/disks/Elements/backups", "backup@nas.example.com:/srv/backups".
export function whereText(d: Pick<Destination, 'disk' | 's3' | 'ssh'>): string {
  if (d.disk) return localPath(d)
  if (d.s3) return [d.s3.address, d.s3.bucket, d.s3.folder].filter(Boolean).join('/')
  return d.ssh ? `${d.ssh.user}@${d.ssh.host}:${d.ssh.folder}` : ''
}

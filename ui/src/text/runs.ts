import type { DamagedFile, RestoreInfo, Run, RunStep } from '@/api/types'

import { clock, dateOnly, dayMonth } from './dates'
import { cap, list, num, plural, size, timeLeft, took } from './numbers'
import type { State } from './states'

export function runTitle(r: Run): string {
  const at = r.destination_name ?? ''
  switch (r.kind) {
    case 'backup':
      return r.job_name ?? ''
    case 'copy':
      return r.job_name || `${r.from_name ?? ''} to ${at}`
    case 'tidy':
      return `Pruning of ${at}`
    case 'check':
      return `Check of ${at}`
    case 'repair':
      return `Repair of ${at}`
    case 'restore':
      return `Restore of ${restoredWhat(r.restore)}`
    case 'pause':
      return 'Backups paused'
    case 'resume':
      return 'Backups resumed'
  }
}

export const runIcons: Record<Run['kind'], string> = {
  backup: 'history',
  copy: 'files-o',
  restore: 'undo',
  tidy: 'recycle',
  check: 'stethoscope',
  repair: 'wrench',
  pause: 'pause',
  resume: 'play',
}

const states: Record<Run['state'], State> = {
  queued: ['off', 'Waiting for its turn'],
  running: ['running', 'Running'],
  done: ['on', 'Done'],
  warnings: ['attention', 'Done with warnings'],
  failed: ['failed', 'Failed'],
  stopped: ['off', 'Stopped'],
  waiting: ['attention', 'Waiting'],
}

export function runState(r: Run): State {
  if (r.kind === 'pause') return ['off', 'Paused']
  if (r.kind === 'resume') return ['on', 'Resumed']
  if (r.damaged && r.state !== 'running') return ['failed', 'Damage found']
  return states[r.state]
}

export const runTook = (r: Run) =>
  r.started && r.finished && r.kind !== 'pause' && r.kind !== 'resume'
    ? took((Date.parse(r.finished) - Date.parse(r.started)) / 1000)
    : ''

// movedBytes is what a run stored, sent or put back.
export const movedBytes = (r: Run) => (r.kind === 'restore' ? r.restore?.size : r.kind === 'copy' ? r.sent : r.added)

export const movedText = (r: Run) => {
  const n = movedBytes(r)
  return n ? size(n) : ''
}

// filesChanged counts new files with changed ones, as the owner does.
export function filesChanged(r: Run): number | undefined {
  if (r.kind === 'restore') return r.restore?.files
  if (r.files_new === undefined && r.files_changed === undefined) return undefined
  return (r.files_new ?? 0) + (r.files_changed ?? 0)
}

function outcome(r: Run): string {
  switch (r.kind) {
    case 'copy':
      return r.copied === undefined ? '' : `${plural(r.copied, 'backup')} copied`
    case 'tidy': {
      if (r.removed === undefined) return ''
      const how = r.unused === undefined ? '' : ' without downloading'
      const left = r.unused ? `, ${size(r.unused)} left unused` : ''
      return `${plural(r.removed, 'expired backup')} removed${how}: ${size(r.freed ?? 0)} freed${left}`
    }
    case 'check':
      if (r.read === undefined) return ''
      return `Read back ${r.percent ?? 0}% (${size(r.read)}): ${damageWord(r.damaged)}`
    case 'repair': {
      if (r.damaged) return damageWord(r.damaged)
      const n = r.steps?.length ?? 0
      if (!n) return 'Nothing was lost'
      if (!r.from_name) return 'What was damaged is dropped, and everything else can be restored'
      return `${n === 1 ? 'The damaged backup is' : `The ${num(n)} damaged backups are`} whole again, from ${r.from_name}`
    }
    case 'restore': {
      const x = r.restore
      if (!x) return ''
      if (isApp(x)) return `As it was on ${dateOnly(x.snapshot_time)}`
      const where = x.to ? `put in ${x.to}` : `put back where ${x.files === 1 ? 'it was' : 'they were'}`
      return `${x.files === undefined ? 'Files' : plural(x.files, 'file')} ${where}, as on ${dateOnly(x.snapshot_time)}`
    }
    case 'pause':
      return 'Nothing runs on schedule until it is resumed'
  }
  return ''
}

const damageWord = (n?: number) => (n ? `${plural(n, 'piece')} ${n === 1 ? 'is' : 'are'} damaged` : 'all good')

// runNote is what a run did apart from where it went, or what went wrong.
export function runNote(r: Run): string {
  if (r.detail) return r.detail
  if (r.unreadable) return `${plural(r.unreadable, 'file')} couldn't be read`
  return r.state === 'done' || r.state === 'warnings' || r.damaged ? outcome(r) : ''
}

export function runDetail(r: Run): string {
  const note = runNote(r)
  if (r.kind !== 'backup' || (r.state !== 'done' && r.state !== 'warnings')) return note
  return `Backed up to ${r.destination_name}${note ? `. ${note}` : ''}`
}

const isApp = (x: RestoreInfo) => x.item_kinds?.[0] === 'app'

// restoredWhat: "documents/Taxes/2025", "3 folders", "3 items" for files and
// folders together.
export function restoredWhat(x?: RestoreInfo): string {
  if (!x) return ''
  if (x.items.length === 1) return x.item_kinds?.[0] === 'settings' ? "this server's settings" : x.items[0]!
  const kinds = new Set(x.item_kinds)
  return plural(x.items.length, kinds.size === 1 ? [...kinds][0]! : 'item')
}

// restoredTitle and restoredText are what the Restore tab says once it is done.
export function restoredTitle(x: RestoreInfo): string {
  const what = restoredWhat(x)
  if (x.item_kinds?.[0] === 'settings') return `${cap(what)} are back`
  return `${what} ${x.items.length === 1 ? 'is' : 'are'} back`
}

export function restoredText(x: RestoreInfo): string {
  const date = dateOnly(x.snapshot_time)
  if (isApp(x) && !x.to) {
    const aside = x.aside?.length
      ? ` What it had before is beside it, named "before-restore", until you delete it.`
      : ''
    return `As it was on ${date}.${aside}`
  }
  if (x.to) return `Put in ${x.to}, as on ${date}.`
  if (x.item_kinds?.[0] === 'settings') {
    return `The chosen files are as they were on ${date}. Restart the server for all of them to take effect.`
  }
  const kept = x.renamed
    ? ` ${plural(x.renamed, 'file')} that ${x.renamed === 1 ? 'was' : 'were'} there and different ${x.renamed === 1 ? 'was' : 'were'} kept beside ${x.renamed === 1 ? 'it' : 'them'}, named "... (before restore)".`
    : ''
  return `Put back where ${x.items.length === 1 ? 'it was' : 'they were'}, as on ${date}.${kept}`
}

const doing: Record<Run['kind'], string> = {
  backup: 'Backing up',
  copy: 'Copying',
  restore: 'Restoring',
  tidy: 'Pruning',
  check: 'Checking',
  repair: 'Repairing',
  pause: '',
  resume: '',
}

// runningTitle: "Backing up Server and apps", "Checking USB disk".
export function runningTitle(r: Run): string {
  const what =
    r.kind === 'restore'
      ? restoredWhat(r.restore)
      : r.kind === 'backup' || r.kind === 'copy'
        ? runTitle(r)
        : (r.destination_name ?? '')
  return `${doing[r.kind]} ${what}`
}

function startedText(r: Run): string {
  const at = clock(r.started ?? r.queued)
  switch (r.trigger) {
    case 'missed':
      return `Started at ${at}, since its time passed while the server was off`
    case 'array':
      return `Started at ${at}, when the array started`
    default:
      return `Started at ${at}`
  }
}

// runningText: "To USB disk. Started at 09:27".
export function runningText(r: Run): string {
  if (r.kind === 'copy') return 'Only what is new is sent'
  if (r.kind === 'restore') return `From ${r.destination_name ?? ''}`
  if (r.kind === 'repair' && r.from_name) return `From ${r.from_name}. ${startedText(r)}`
  return r.kind === 'backup' ? `To ${r.destination_name ?? ''}. ${startedText(r)}` : startedText(r)
}

const stepOf = (r: Run): RunStep | undefined => r.steps?.[r.progress?.step ?? -1]

// runNow is what a run does now: "plex: stopped for its backup".
export function runNow(r: Run): string {
  const p = r.progress
  const s = stepOf(r)
  switch (r.kind) {
    case 'backup':
      if (!s) return 'Reading what changed'
      if (s.kind === 'app') return `${s.label}: ${modeWords[s.mode ?? 'stop'][1].toLowerCase()}`
      return s.kind === 'settings' ? "This server's settings" : `Reading ${p?.reading || s.label}`
    case 'copy':
      return s ? stepName(s) : 'Reading what changed'
    case 'repair':
      if (!s) return 'Looking for what is damaged'
      return r.from_name ? `Getting back ${s.label} from ${r.from_name}` : `Dropping what is damaged from ${s.label}`
    case 'restore':
      return 'Putting files back'
    case 'check':
      return 'Reading back part of what is stored'
    default:
      return 'Removing what expired backups no longer need'
  }
}

// runFigures are its live numbers, the first with the part to stress:
// "164,252" and " of 315,870 files looked at · 160 MB/s · About 6 minutes left".
export function runFigures(r: Run, uploadLimit = 0): { strong: string; rest: string } {
  const p = r.progress
  if (!p) return { strong: '', rest: '' }
  let strong = ''
  const rest: string[] = []
  if (p.files_done !== undefined && p.files_total) {
    strong = num(p.files_done)
    rest.push(` of ${num(p.files_total)} files${r.kind === 'backup' ? ' looked at' : ''}`)
  } else if (p.backups_total) {
    strong = num(Math.min(p.backups_total, (p.backups_done ?? 0) + 1))
    rest.push(` of ${plural(p.backups_total, 'backup')}`)
  } else if (p.bytes_done !== undefined && p.bytes_total) {
    strong = size(p.bytes_done)
    rest.push(` of ${size(p.bytes_total)}`)
  }
  if (p.speed) {
    const held = uploadLimit > 0 && p.speed >= ((uploadLimit * 1e6) / 8) * 0.95
    rest.push(`${size(p.speed)}/s${held ? ', the upload limit' : ''}`)
  }
  if (p.seconds_left !== undefined) rest.push(timeLeft(p.seconds_left))
  return { strong, rest: rest.join(' · ') }
}

// stepName is a step's source, with its date for one of several of a backup.
export const stepName = (s: RunStep) => `${s.label}${s.at ? `, ${dateOnly(s.at)}` : ''}`

// stepNote is the few words after a step, then what the daemon says of it.
export function stepNote(s: RunStep, ended = false): string {
  if (s.state === 'skipped' || s.state === 'failed') return s.detail || (s.state === 'failed' ? 'Failed' : 'Left out')
  const did = s.kind === 'app' ? appNote(s, ended) : ''
  return [did, s.detail].filter(Boolean).join('. ')
}

// modeWords are what is said of an app before its backup, during it, after it,
// and once the run is over.
const modeWords: Record<NonNullable<RunStep['mode']>, [string, string, string, string]> = {
  stop: ['Stops for its backup', 'Stopped for its backup', 'Started again', 'Stopped, then started again'],
  keep: ['Keeps running', 'Keeps running', 'Kept running', 'Kept running'],
  pause: ['Pauses for its backup', 'Paused for its backup', 'Resumed', 'Paused, then resumed'],
  snapshot: ['Read from a snapshot', 'Read from a snapshot', 'Snapshot merged', 'Read from a snapshot'],
}

function appNote(s: RunStep, ended: boolean): string {
  const words = modeWords[s.mode ?? 'stop']
  if (s.state === 'waiting') return words[0]
  return s.state === 'running' ? words[1] : words[ended ? 3 : 2]
}

// stoppedApp is whether a backup has stopped or paused an app now.
export function stoppedApp(r: Run): boolean {
  const s = stepOf(r)
  return r.kind === 'backup' && s?.kind === 'app' && (s.mode === 'stop' || s.mode === 'pause')
}

// damagedText: "In 9 older backups of Documents and photos, 6 October to 13 December".
export function damagedText(f: DamagedFile): string {
  const range = f.first && f.last ? `, ${dayMonth(f.first)} to ${dayMonth(f.last)}` : ''
  return `In ${plural(f.count, 'older backup')} of ${f.backup_name}${range}`
}

import type { Check, Destination, Status } from '@/api/types'

import { dayAt } from './dates'
import { cap, plural, size } from './numbers'

export type Tone = 'on' | 'running' | 'attention' | 'failed' | 'off'
export type State = [tone: Tone, word: string]

const busy: Partial<Record<Destination['state'], string>> = {
  receiving_backup: 'Receiving a backup',
  receiving_copy: 'Receiving a copy',
  copying_from: 'Being copied from',
  restoring_from: 'Being restored from',
  checking: 'Being checked',
  tidying: 'Being pruned',
  repairing: 'Being repaired',
}

export const damaged = (d: Destination) => d.last_check?.outcome === 'damage'

export function destState(d: Destination, arrayUp: boolean, now = new Date()): State {
  if (d.state === 'not_confirmed') return ['attention', "Its recovery key isn't confirmed"]
  if (!arrayUp) return ['off', d.kind === 'disk' ? 'Not mounted' : 'Not used now']
  const doing = busy[d.state]
  if (doing) return ['running', doing]
  if (d.state === 'away') {
    const seen = d.last_seen ? `. Last seen ${dayAt(d.last_seen, now).replace(/^[TY]/, (c) => c.toLowerCase())}` : ''
    return ['attention', `${cap(d.problem || "it isn't there")}${seen}`]
  }
  if (d.state === 'unreachable') return ['failed', `Can't connect${d.problem ? `: ${d.problem}` : ''}`]
  return damaged(d) ? ['failed', 'Damage found'] : ['on', 'Ready']
}

// checkText: "Sunday 6 December: 5% (517 GB) read back, all good".
export function checkText(c: Check | undefined, now = new Date()): string {
  if (!c) return 'Not checked yet'
  const found =
    c.outcome === 'damage'
      ? `damage found in ${plural(c.damaged ?? 0, 'piece')}`
      : `${c.percent}% (${size(c.read)}) read back, all good`
  return `${dayAt(c.at, now)}: ${found}`
}

// arrayWord is the array's state as the headline, or '' while it is started.
export function arrayWord(s: Status): string {
  const words = {
    started: '',
    starting: 'The array is starting',
    stopping: 'The array is stopping',
    stopped: 'The array is stopped',
  }
  return words[s.array.state]
}

// needing is what needs the owner, without the stopped array, which the
// headline says already.
export const needing = (s: Status) => s.attention.filter((a) => a.kind !== 'array_stopped')

// headline is the Overview's state while nothing runs.
export function headline(s: Status): State {
  if (s.paused) return ['attention', 'Backups are paused']
  const array = arrayWord(s)
  if (array) return ['attention', array]
  switch (s.state) {
    case 'not_set_up':
      return ['off', 'Nothing is backed up yet']
    case 'not_backed_up':
      return ['attention', 'Nothing has been backed up yet']
    case 'attention':
    case 'failed': {
      const n = needing(s).length
      return [s.state, n ? `${plural(n, 'thing')} ${n === 1 ? 'needs' : 'need'} attention` : (s.title ?? '')]
    }
    default:
      return ['on', 'All jobs are up to date']
  }
}

// onDisk places the data folder in a sentence: "the cache pool", "disk3".
export const onDisk = (name: string) => (/^disk\d+$/.test(name) ? name : `the ${name} pool`)

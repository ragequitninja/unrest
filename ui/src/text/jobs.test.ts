import { beforeEach, expect, test } from 'vitest'

import type { Backup, Copy } from '@/api/types'

import { setZone } from './dates'
import { appsText, copyState, holdsText, keepCount, keepText, nextOfBackup, nextOfCopy, scheduleText, whereText } from './jobs'

const now = new Date('2026-12-29T09:41:00Z')
const idle = { paused: false, arrayUp: true, queued: false }
const names = (id: string) => ({ usb: 'USB disk', b2: 'Backblaze B2' })[id] ?? 'nowhere'

beforeEach(() => setZone('UTC'))

test('schedules', () => {
  expect(scheduleText({ frequency: 'hourly', every: 1 })).toBe('Every hour')
  expect(scheduleText({ frequency: 'hourly', every: 6 })).toBe('Every 6 hours')
  expect(scheduleText({ frequency: 'daily', time: '03:00' })).toBe('Every day at 03:00')
  expect(scheduleText({ frequency: 'weekly', day: 'sunday', time: '05:00' })).toBe('Every Sunday at 05:00')
})

test('retention rules', () => {
  expect(keepText({ days: 7, weeks: 4, months: 12, years: 0 })).toBe(
    'Every backup for 7 days, one a week for 4 weeks and one a month for a year',
  )
  expect(keepText({ days: 0, weeks: 0, months: 24, years: 1 })).toBe('One a month for 2 years and one a year for 1 year')
  expect(keepText({ days: 0, weeks: 0, months: 0, years: 0 })).toBe('Only the latest backup')
  const rule = { preset: 'recommended' as const, days: 7, weeks: 4, months: 12, years: 0 }
  expect(keepCount(rule, { frequency: 'daily' })).toBe(23)
  expect(keepCount(rule, { frequency: 'hourly', every: 6 })).toBe(44)
  expect(keepCount(rule, { frequency: 'weekly' })).toBe(17)
})

test('what a job holds', () => {
  const apps = [
    { id: 'container:plex', mode: 'stop' as const },
    { id: 'media', mode: 'stop' as const },
    { id: 'vm:Windows 11', mode: 'pause' as const },
  ]
  const folders = [{ path: '/mnt/user/photos', kind: 'share' as const, label: 'photos' }]
  expect(holdsText({ settings: true, apps, folders })).toBe('Server settings, 1 container, 1 stack, 1 VM, photos')
  expect(appsText([...apps, { id: 'forgejo', mode: 'keep' }])).toBe('1 container, 2 stacks, 1 VM')
  expect(holdsText({ settings: false, apps: [], folders: [] })).toBe('Nothing yet')
})

test('the next run of a backup', () => {
  const b = { next_run: '2026-12-30T03:00:00Z' } as Backup
  expect(nextOfBackup(b, idle, now)).toBe('Tonight 03:00')
  expect(nextOfBackup(b, { ...idle, queued: true }, now)).toBe('Waiting for its turn')
  expect(nextOfBackup(b, { ...idle, paused: true }, now)).toBe('Paused')
  expect(nextOfBackup(b, { ...idle, arrayUp: false }, now)).toBe('When the array starts')
  expect(nextOfBackup({ next_run: '2027-01-03T05:00:00Z' } as Backup, { ...idle, arrayUp: false }, now)).toBe(
    'Sun 3 Jan 05:00',
  )
  expect(nextOfBackup({ ...b, not_running: 'no_destination' }, idle, now)).toBe('Not running')
})

test('the next run and the state of a copy', () => {
  const c = { from_id: 'usb', to_id: 'b2', when: { mode: 'after' }, state: 'up_to_date', waiting: 0 } as Copy
  expect(nextOfCopy(c, idle, now)).toBe('After the next backup')
  expect(nextOfCopy({ ...c, when: { mode: 'manual' } }, { ...idle, paused: true }, now)).toBe('Only manually')
  expect(copyState(c, names, true, now)).toEqual(['on', 'Up to date'])
  expect(copyState({ ...c, up_to: '2026-12-27T06:00:00Z' }, names, true, now)[1]).toBe('Up to date with Sunday')
  expect(copyState({ ...c, state: 'behind', waiting: 2 }, names, true, now)).toEqual(['failed', '2 backups waiting'])
  expect(copyState({ ...c, state: 'behind' }, names, true, now)[1]).toBe('The last copy failed')
  expect(copyState({ ...c, state: 'waiting', waiting_for: 'usb' }, names, true, now)[1]).toBe('Waiting for USB disk')
  expect(copyState(c, names, false, now)[1]).toBe('Waiting for the array')
})

test('where a destination is', () => {
  expect(whereText({ disk: { place: '/mnt/disks/Elements', folder: 'backups' } })).toBe('/mnt/disks/Elements/backups')
  expect(whereText({ ssh: { host: 'nas', port: 22, user: 'backup', folder: '/srv/b' } })).toBe('backup@nas:/srv/b')
})

import { expect, test } from 'vitest'

import type { App, Backup } from '@/api/types'
import { changed, clone } from '@/dirty'

import { appSize, comesText, fromBackup, lines, newBackup, newCopy, newName, overlap, tidyPath, toBackup, toCopy } from './job'

const plex: App = {
  id: 'container:plex',
  name: 'plex',
  kind: 'container',
  icon: false,
  installed: true,
  running: true,
  containers: ['plex'],
  backup_ids: [],
  parts: [
    { kind: 'template', label: 'my-plex.xml', path: '/boot/my-plex.xml', size: 6000, files: 1 },
    { kind: 'folder', label: 'appdata/plex', path: '/mnt/user/appdata/plex', size: 38e9, files: 200 },
    { kind: 'folder', label: 'transcode', path: '/mnt/cache/transcode', size: 6e9, files: 3 },
    { kind: 'files', label: 'media', path: '/mnt/user/media', share: 'media', size: 8e12 },
  ],
}
const saved: Backup = {
  id: 'b1',
  name: 'Docs',
  settings: false,
  apps: [{ id: 'container:plex', mode: 'stop' }],
  folders: [{ path: '/mnt/user/documents', kind: 'share', label: 'documents' }],
  exclude: ['*.tmp'],
  destination_id: 'usb',
  schedule: { frequency: 'weekly', day: 'sunday', time: '05:10' },
  keep: { preset: 'fewer', days: 7, weeks: 4, months: 3, years: 0 },
  extra_options: '--read-concurrency 4',
  size: 0,
  files: 0,
}

test('what an app brings', () => {
  expect(appSize(plex)).toEqual({ size: 44e9 + 6000, files: 204 })
  expect(appSize(plex, ['/mnt/cache/transcode']).size).toBe(38e9 + 6000)
  expect(comesText(plex)).toBe('Template and 2 folders')
  expect(comesText(plex, ['/mnt/cache/transcode'])).toBe('Template and 1 folder, 1 left out')
})

test('a new job has nothing in it', () => {
  expect(toBackup(newBackup('usb'))).toMatchObject({
    settings: false,
    apps: [],
    folders: [],
    destination_id: 'usb',
    schedule: { frequency: 'daily', time: '03:00' },
  })
})

test('a saved job comes out as it went in', () => {
  expect(toBackup(fromBackup(saved))).toEqual({
    name: 'Docs',
    settings: false,
    apps: [{ id: 'container:plex', mode: 'stop' }],
    folders: ['/mnt/user/documents'],
    exclude: ['*.tmp'],
    destination_id: 'usb',
    schedule: { frequency: 'weekly', day: 'sunday', time: '05:10' },
    keep: { preset: 'fewer', days: 7, weeks: 4, months: 3, years: 0 },
    extra_options: '--read-concurrency 4',
  })
})

test('a change sends only itself', () => {
  const base = fromBackup(saved)
  const form = clone(base)
  form.schedule.every = 12
  expect(changed(toBackup(form), toBackup(base))).toEqual({})
  form.schedule.frequency = 'hourly'
  form.exclude = ' *.tmp \n\n*.iso\n*.iso'
  form.keep = { ...form.keep, preset: 'custom', days: '' as unknown as number, years: 2.7 }
  expect(changed(toBackup(form), toBackup(base))).toEqual({
    schedule: { frequency: 'hourly', every: 12 },
    exclude: ['*.tmp', '*.iso'],
    keep: { preset: 'custom', days: 0, weeks: 4, months: 3, years: 2 },
  })
})

test('a command without its spaces, and none when empty', () => {
  const form = fromBackup(saved)
  form.apps = [{ id: 'db', mode: 'keep', commands: { pg: ' dump ', web: ' ' }, skip: [] }]
  expect(toBackup(form).apps).toEqual([{ id: 'db', mode: 'keep', commands: { pg: 'dump' } }])
  form.apps = [{ id: 'db', mode: 'keep', commands: { pg: '  ' } }]
  expect(toBackup(form).apps).toEqual([{ id: 'db', mode: 'keep' }])
})

test('names for a job without one', () => {
  const form = newBackup()
  const plexed = [{ id: 'container:plex', mode: 'stop' as const }]
  expect(newName(form, [])).toBe('Backup')
  expect(newName(form, ['Backup', 'Backup 2'])).toBe('Backup 3')
  expect(newName({ ...form, settings: true }, [])).toBe('Server settings')
  expect(newName({ ...form, settings: true, apps: plexed }, [])).toBe('Server and containers')
  expect(newName({ ...form, apps: plexed }, [])).toBe('Containers')
  const all = [...plexed, { id: 'vm:Home', mode: 'pause' as const }]
  expect(newName({ ...form, settings: true, apps: all }, [])).toBe('Server, containers and VMs')
  expect(newName({ ...form, apps: all.slice(1), folders: ['/mnt/user/documents'] }, [])).toBe('VMs')
  expect(newName({ ...form, folders: ['/mnt/user/documents', '/mnt/user/photos'] }, [])).toBe('Documents and photos')
})

test('folders', () => {
  expect(tidyPath(' /mnt//user/photos/ ')).toBe('/mnt/user/photos')
  expect(overlap('/mnt/user/photos', ['/mnt/user/photos'])).toBe('Already in this backup job.')
  expect(overlap('/mnt/user/photos/2024', ['/mnt/user/photos'])).toContain('with the rest of /mnt/user/photos')
  expect(overlap('/mnt/user/photos2', ['/mnt/user/photos'])).toBe('')
  expect(lines('a\r\n b')).toEqual(['a', 'b'])
})

test('copies', () => {
  const form = newCopy('usb', 'b2')
  expect(toCopy(form)).toMatchObject({ all: true, backup_ids: [], when: { mode: 'after' }, keep: { preset: 'same' } })
  form.mode = 'schedule'
  form.all = false
  form.backup_ids = ['b1']
  form.extra_options = ' -o s3.connections=8 '
  expect(toCopy(form)).toMatchObject({
    backup_ids: ['b1'],
    when: { mode: 'schedule', schedule: { frequency: 'daily', time: '05:00' } },
    extra_options: '-o s3.connections=8',
  })
})

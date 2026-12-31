import { beforeEach, expect, test } from 'vitest'

import type { Run } from '@/api/types'

import { setZone } from './dates'
import {
  filesChanged,
  restoredText,
  restoredTitle,
  runDetail,
  runFigures,
  runningText,
  runningTitle,
  runNow,
  runState,
  runTitle,
  stepName,
  stepNote,
} from './runs'

const run = (more: Partial<Run>): Run => ({
  id: 'r1',
  kind: 'backup',
  state: 'done',
  trigger: 'user',
  queued: '2026-12-29T09:27:00Z',
  started: '2026-12-29T09:27:00Z',
  job_name: 'Server and apps',
  destination_name: 'USB disk',
  ...more,
})

beforeEach(() => setZone('UTC'))

test('a finished backup', () => {
  const r = run({ files_new: 11, files_changed: 200, unreadable: 3, state: 'warnings' })
  expect(runTitle(r)).toBe('Server and apps')
  expect(runState(r)).toEqual(['attention', 'Done with warnings'])
  expect(runDetail(r)).toBe("Backed up to USB disk. 3 files couldn't be read")
  expect(filesChanged(r)).toBe(211)
  expect(filesChanged(run({}))).toBeUndefined()
})

test('a check that found damage', () => {
  const r = run({ kind: 'check', percent: 5, read: 517e9, damaged: 3 })
  expect(runTitle(r)).toBe('Check of USB disk')
  expect(runState(r)).toEqual(['failed', 'Damage found'])
  expect(runDetail(r)).toBe('Read back 5% (517 GB): 3 pieces are damaged')
})

test('a pruning', () => {
  expect(runDetail(run({ kind: 'tidy', removed: 6, freed: 4.1e9, unused: 2.2e9 }))).toBe(
    '6 expired backups removed without downloading: 4.1 GB freed, 2.2 GB left unused',
  )
})

test('the run going', () => {
  const r = run({
    state: 'running',
    steps: [{ kind: 'app', name: 'plex', label: 'plex', state: 'running', mode: 'stop' }],
    progress: { permille: 520, step: 0, files_done: 164252, files_total: 315870, speed: 6e6, seconds_left: 370 },
  })
  expect(runningTitle(r)).toBe('Backing up Server and apps')
  expect(runningText(r)).toBe('To USB disk. Started at 09:27')
  expect(runNow(r)).toBe('plex: stopped for its backup')
  expect(runFigures(r)).toEqual({
    strong: '164,252',
    rest: ' of 315,870 files looked at · 6.0 MB/s · About 6 minutes left',
  })
  expect(runFigures(r, 50).rest).toContain('6.0 MB/s, the upload limit')
})

test('what a step says', () => {
  const step = { kind: 'app' as const, name: 'redis', label: 'redis', mode: 'keep' as const }
  expect(stepNote({ ...step, state: 'waiting' })).toBe('Keeps running')
  expect(stepNote({ ...step, state: 'done' })).toBe('Kept running')
  expect(stepNote({ ...step, mode: 'stop', state: 'done' })).toBe('Started again')
  expect(stepNote({ ...step, mode: 'stop', state: 'done' }, true)).toBe('Stopped, then started again')
  expect(stepNote({ ...step, mode: 'pause', state: 'running' })).toBe('Paused for its backup')
  expect(stepNote({ ...step, mode: 'snapshot', state: 'done' })).toBe('Snapshot merged')
  expect(stepNote({ ...step, state: 'failed', detail: 'It is gone' })).toBe('It is gone')
  expect(stepNote({ ...step, state: 'done', detail: 'It was busy.' })).toBe('Kept running. It was busy.')
  const mended = { kind: 'backup' as const, name: 'x', label: 'Photos', at: '2026-12-13T03:30:00Z', state: 'done' as const }
  expect(stepNote({ ...mended, detail: 'What was damaged is dropped.' })).toBe('What was damaged is dropped.')
  expect(stepName(mended)).toBe('Photos, Sun 13 Dec')
  expect(stepName({ ...step, state: 'done' })).toBe('redis')
})

test('a finished restore', () => {
  const x = {
    items: ['documents/Taxes/2025'],
    item_kinds: ['folder' as const],
    snapshot_time: '2026-12-29T03:30:00Z',
    existing: 'keep_both' as const,
  }
  expect(restoredTitle(x)).toBe('documents/Taxes/2025 is back')
  expect(restoredText({ ...x, renamed: 1 })).toMatch(
    /^Put back where it was, as on Tue 29 Dec.*\. 1 file that was there and different was kept beside it, named "\.\.\. \(before restore\)"\.$/,
  )
  expect(restoredText({ ...x, to: '/mnt/user/restored' })).toMatch(/^Put in \/mnt\/user\/restored, as on Tue 29 Dec/)
  expect(restoredTitle({ ...x, items: ['settings'], item_kinds: ['settings'] })).toBe("This server's settings are back")
  expect(restoredTitle({ ...x, items: ['a', 'b'], item_kinds: ['folder', 'file'] })).toBe('2 items are back')
})

import { afterEach, beforeEach, expect, test } from 'vitest'

import { clock, dateOption, dayAt, dayLong, dayMonth, midSentence, ranAt, runsAt, runsAtText, setZone, weekday } from './dates'

const now = '2026-12-29T09:41:00Z'

beforeEach(() => setZone('Europe/London'))
afterEach(() => setZone())

test('times are on the server’s clock', () => {
  const at = '2026-12-29T02:00:00Z'
  setZone('Europe/Amsterdam')
  expect(clock(at)).toBe('03:00')
  setZone('America/New_York')
  expect(ranAt(at, now)).toBe('Mon 28 Dec 21:00')
  setZone('Not/AZone')
  expect(clock(at)).toMatch(/^\d\d:00$/)
})

test.each([
  ['2026-12-29T03:00:00Z', 'Today 03:00'],
  ['2026-12-28T19:12:00Z', 'Mon 28 Dec 19:12'],
  ['2025-12-01T03:00:00Z', 'Mon 1 Dec 2025 03:00'],
])('ran at %s', (at, text) => expect(ranAt(at, now)).toBe(text))

test.each([
  ['2026-12-29T18:00:00Z', 'Tonight 18:00', 'tonight at 18:00'],
  ['2026-12-29T12:00:00Z', 'Today 12:00', 'today at 12:00'],
  ['2026-12-30T03:00:00Z', 'Tonight 03:00', 'tonight at 03:00'],
  ['2026-12-30T07:00:00Z', 'Tomorrow 07:00', 'tomorrow at 07:00'],
  ['2027-01-03T05:00:00Z', 'Sun 3 Jan 05:00', 'Sun 3 Jan at 05:00'],
])('runs at %s', (at, text, within) => {
  expect(runsAt(at, now)).toBe(text)
  expect(runsAtText(at, now)).toBe(within)
})

test.each([
  ['2026-12-29T03:39:00Z', 'Today at 03:39'],
  ['2026-12-28T03:39:00Z', 'Yesterday at 03:39'],
  ['2026-12-27T06:11:00Z', 'Sunday at 06:11'],
  ['2026-12-06T08:00:00Z', 'Sunday 6 December'],
])('day at %s', (at, text) => expect(dayAt(at, now)).toBe(text))

test('days', () => {
  expect(dayLong('2027-01-03T06:00:00Z', now)).toBe('Sunday 3 January')
  expect(dayMonth('2026-09-12T06:00:00Z', now)).toBe('12 September')
  expect(weekday('2026-12-27T06:00:00Z', now)).toBe('Sunday')
  expect(weekday('2026-12-06T06:00:00Z', now)).toBe('6 December')
  expect(dateOption('2026-12-29T03:30:00Z', now)).toBe('Tue 29 Dec, 03:30')
  expect(midSentence('Today at 03:00')).toBe('today at 03:00')
  expect(midSentence('Tuesday 1 December')).toBe('Tuesday 1 December')
})

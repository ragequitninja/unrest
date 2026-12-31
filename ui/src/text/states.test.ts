import { beforeEach, expect, test } from 'vitest'

import type { Destination, Status } from '@/api/types'

import { setZone } from './dates'
import { checkText, destState, headline, needing } from './states'

const now = new Date('2026-12-29T09:41:00Z')
const usb = { kind: 'disk', state: 'ready' } as Destination
const status = (more: Partial<Status>) => ({ paused: false, state: 'ok', array: { state: 'started' }, attention: [], ...more }) as unknown as Status

beforeEach(() => setZone('UTC'))

test('destinations', () => {
  expect(destState(usb, true)).toEqual(['on', 'Ready'])
  expect(destState(usb, false)).toEqual(['off', 'Not mounted'])
  expect(destState({ ...usb, state: 'receiving_backup' }, true)).toEqual(['running', 'Receiving a backup'])
  expect(destState({ ...usb, state: 'unreachable', problem: 'no answer' }, true)).toEqual(['failed', "Can't connect: no answer"])
  expect(destState({ ...usb, state: 'away', last_seen: '2026-12-28T10:00:00Z' }, true, now)[1]).toMatch(/Last seen yesterday at 10:00$/)
  const check = { at: '2026-12-06T08:00:00Z', outcome: 'damage' as const, percent: 5, read: 1, damaged: 3 }
  expect(destState({ ...usb, last_check: check }, true)).toEqual(['failed', 'Damage found'])
  expect(checkText(check, now)).toBe('Sunday 6 December: damage found in 3 pieces')
  expect(checkText(undefined)).toBe('Not checked yet')
})

test('the headline', () => {
  expect(headline(status({}))).toEqual(['on', 'All jobs are up to date'])
  expect(headline(status({ paused: true, state: 'failed' }))[1]).toBe('Backups are paused')
  expect(headline(status({ array: { state: 'stopping', mover: false, parity_check: false } }))[1]).toBe('The array is stopping')
  const attention = [{ kind: 'array_stopped' }, { kind: 'damage_found' }] as Status['attention']
  expect(needing(status({ attention }))).toHaveLength(1)
  expect(headline(status({ state: 'failed', attention }))).toEqual(['failed', '1 thing needs attention'])
})

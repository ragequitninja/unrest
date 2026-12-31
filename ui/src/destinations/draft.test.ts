import { expect, test } from 'vitest'

import type { Destination } from '@/api/types'

import { defaultName, details, filled, fromDestination, needsTest, newDraft, toInput, trust } from './draft'
import { heldHolds, placeText, testLines } from './words'

const b2: Destination = {
  id: 'b2',
  name: 'B2',
  kind: 's3',
  s3: { provider: 'b2', address: 's3.example.com', bucket: 'b', folder: 'f', access_key_id: 'AK', connection: 'https', secret_set: true },
  pack_size: 64,
  compression: 'auto',
  extra_options: '',
  state: 'ready',
  held: 0,
  held_elsewhere: 0,
}

test('S3 fields only MinIO has stay behind for the others', () => {
  const d = newDraft('s3')
  Object.assign(d.s3, { bucket: ' b ', access_key_id: 'AK', secret_access_key: 's', region: 'x', connection: 'own_certificate' })
  expect(toInput(d, 'Backblaze B2')).toMatchObject({ name: 'Backblaze B2', s3: { bucket: 'b', connection: 'https' } })
  expect(toInput(d).s3).not.toHaveProperty('region')
  d.s3.provider = 'other'
  trust(d, 'AB:CD')
  expect(toInput(d).s3).toMatchObject({ region: 'x', connection: 'own_certificate', fingerprint: 'AB:CD' })
})

test('the password is never part of a destination', () => {
  const d = newDraft('ssh')
  Object.assign(d.ssh, { host: 'nas.home', folder: '/srv' })
  expect(filled(d)).toBe(true)
  d.signIn = 'password'
  expect(filled(d)).toBe(false)
  d.password = 'hunter2'
  expect(filled(d)).toBe(true)
  expect(JSON.stringify(toInput(d))).not.toContain('hunter2')
})

test('a saved secret stays with the daemon', () => {
  const d = fromDestination(b2)
  expect(filled(d)).toBe(false)
  expect(filled(d, true)).toBe(true)
  expect(toInput(d).s3).not.toHaveProperty('secret_access_key')
})

test('what needs a test', () => {
  const from = fromDestination(b2)
  expect(needsTest({ ...fromDestination(b2), name: 'New', pack_size: 128 }, from)).toBe(false)
  expect(needsTest({ ...fromDestination(b2), extra_options: '-o s3.connections=8' }, from)).toBe(true)
  const d = fromDestination(b2)
  d.s3.secret_access_key = 'new'
  expect(needsTest(d, from)).toBe(true)
  expect(details({ ...d, name: 'x' })).toBe(details(d))
})

test('names for a destination without one', () => {
  expect(defaultName(newDraft(), { label: 'Cache pool' })).toBe('Cache pool')
  expect(defaultName(newDraft(), { label: 'WD Elements', usb: true })).toBe('USB disk')
  const d = newDraft('ssh')
  d.ssh.host = 'nas.example.com'
  expect(defaultName(d)).toBe('Nas')
  d.ssh.host = '192.168.1.30'
  expect(defaultName(d)).toBe('192.168.1.30')
})

test('words', () => {
  const place = { name: 'Elements', label: 'WD Elements 14 TB', path: '/mnt/disks/Elements', usb: true, free: 3.66e12 }
  expect(placeText(place, true)).toBe('Elements: WD Elements 14 TB, USB, 3.66 TB free')
  expect(placeText({ name: 'cache', label: 'Cache pool', path: '/mnt/cache', free: 412e9 }, false)).toBe('cache: 412 GB free')
  expect(testLines(newDraft('ssh'))).toHaveLength(4)
  const holds = [
    { kind: 'folder' as const, name: '/mnt/user/photos' },
    { kind: 'app' as const, name: 'container:plex' },
  ]
  expect(heldHolds({ backup_id: 'x', name: 'x', host: 'x', this_server: false, holds, count: 1, first: '', last: '' })).toBe('Plex, photos')
})

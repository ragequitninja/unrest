import { expect, test } from 'vitest'

import type { App, BackupAppInput } from '@/api/types'

import { aboutBox, boxes, commandNote, loose, withCommand } from './parts'

const base = { icon: false, installed: true, running: true, backup_ids: [] }
const stack: App = {
  ...base,
  id: 'media',
  name: 'media',
  kind: 'stack',
  containers: ['db', 'web', 'thumbs', 'cache'],
  images: { db: 'postgres:18', web: 'media/web', thumbs: 'media/thumbs', cache: 'valkey:8' },
  parts: [
    { kind: 'project', label: 'p', path: '/mnt/user/stacks/media', mounts: [{ container: 'db', path: '/mnt/user/stacks/media/db', target: '/db' }] },
    {
      kind: 'folder',
      label: 'appdata/media',
      path: '/mnt/user/appdata/media',
      mounts: [
        { container: 'web', target: '/data' },
        { container: 'web', path: '/mnt/user/appdata/media/sub', target: '/sub' },
        { container: 'thumbs', path: '/mnt/user/appdata/media/thumbs', target: '/thumbs' },
        { container: 'db', target: '/web', read_only: true },
      ],
    },
    { kind: 'volume', label: 'model', path: '/v/_data', mounts: [{ container: 'thumbs', target: '/cache' }] },
    {
      kind: 'files',
      label: 'photos',
      path: '/mnt/user/photos',
      mounts: [
        { container: 'thumbs', target: '/in' },
        { container: 'web', target: '/photos', read_only: true },
      ],
    },
  ],
}
const plex: App = {
  ...base,
  id: 'container:plex',
  name: 'plex',
  kind: 'container',
  containers: ['plex'],
  images: { plex: 'plex' },
  parts: [
    { kind: 'template', label: 'my-plex.xml', path: '/boot/my-plex.xml' },
    { kind: 'folder', label: 'appdata/plex', path: '/mnt/user/appdata/plex', mounts: [{ container: 'plex', target: '/config' }] },
    { kind: 'files', label: 'media', path: '/mnt/user/media', mounts: [{ container: 'plex', target: '/media' }] },
  ],
}
const job = (id: string, more: Partial<BackupAppInput> = {}): BackupAppInput => ({ id, mode: 'stop', ...more })

test('a stack is shown container by container', () => {
  const rows = (name: string) =>
    boxes(stack, job('media'))
      .find((b) => b.name === name)!
      .parts.map((p) => [p.kind, p.name, p.inside, p.shared])
  expect(loose(stack).map((p) => p.name)).toEqual(['p'])
  expect(boxes(stack, job('media')).map((b) => b.name)).toEqual(['db', 'web', 'thumbs', 'cache'])
  expect(rows('db')).toEqual([
    ['project', '/mnt/user/stacks/media/db', '/db', 'in the folder of its compose files'],
    ['folder', '/mnt/user/appdata/media', '/web', 'shared with web'],
  ])
  expect(rows('web')).toEqual([
    ['folder', '/mnt/user/appdata/media', '/data', undefined],
    ['reads', '/mnt/user/photos', undefined, undefined],
  ])
  expect(rows('thumbs')).toEqual([
    ['folder', '/mnt/user/appdata/media/thumbs', '/thumbs', "in web's folder"],
    ['volume', 'model', '/cache', undefined],
    ['files', '/mnt/user/photos', undefined, undefined],
  ])
  expect(boxes(stack, job('media')).map(aboutBox)).toEqual([
    'postgres:18',
    'media/web',
    'media/thumbs',
    'valkey:8 · keeps nothing of its own',
  ])
})

test('a container on its own has all its parts together', () => {
  expect(loose(plex).map((p) => [p.name, p.inside])).toEqual([
    ['my-plex.xml', undefined],
    ['/mnt/user/appdata/plex', '/config'],
    ['/mnt/user/media', undefined],
  ])
  expect(boxes(plex, job(plex.id))).toMatchObject([{ name: 'plex', parts: [] }])
  expect(boxes(undefined, job(plex.id)).map((b) => b.name)).toEqual(['plex'])
})

test('what was kept before containers were told apart', () => {
  const { images: _, ...old } = { ...stack, parts: stack.parts.map(({ mounts: _, ...p }) => p) }
  expect(loose(old)).toHaveLength(4)
  expect(boxes(old, job('media')).map(aboutBox)).toEqual(['', '', '', ''])
})

test('where a command runs, and when', () => {
  const says = (a: BackupAppInput, app?: App) => boxes(app, a).map((b) => commandNote(b, a, app !== plex))
  expect(says(job('media'), stack)[0]).toBe(
    'Runs in db just before the stack is stopped. Have it write to a folder above that is backed up.',
  )
  expect(says(job('media', { mode: 'keep' }), stack)[1]).toContain('Runs in web just before the stack is read.')
  expect(says(job(plex.id), plex)[0]).toContain('Runs in plex just before it is stopped.')
  expect(says(job('media', { commands: { '': 'dump' } }))[0]).toContain('Runs in the first container just before')

  // Docker can come up after the job was opened, when the first was not known yet.
  expect(boxes(stack, job('media', { commands: { '': 'dump' } })).at(-1)!.gone).toBe(false)
  const gone = boxes(stack, job('media', { commands: { old: 'dump', web: 'sync' } })).at(-1)!
  expect([gone.name, aboutBox(gone)]).toEqual(['old', "isn't in the stack any more"])
  expect(commandNote(gone, job('media'), true)).toBe("Doesn't run, as the stack has no such container.")
})

test('a command changed back leaves nothing changed', () => {
  const was = { db: 'dump', web: 'sync' }
  const now = withCommand(withCommand(was, 'db', ''), 'db', 'dump')
  expect(JSON.stringify(now)).toBe(JSON.stringify(was))
  expect(withCommand({ db: 'dump' }, 'db', '')).toBeUndefined()
})

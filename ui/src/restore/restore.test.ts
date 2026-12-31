import { expect, test } from 'vitest'

import type { App, SettingsPart } from '@/api/types'

import { chosenPaths, crumbs, partPaths, settingsPaths, stackAside, usualFolder } from './restore'

test('the way down to a folder', () => {
  expect(crumbs('/mnt/user/documents', '/mnt/user/documents/Taxes/2025').map((c) => c.path)).toEqual([
    '/mnt/user/documents',
    '/mnt/user/documents/Taxes',
    '/mnt/user/documents/Taxes/2025',
  ])
})

test('all of a folder is asked for by its own path', () => {
  expect(chosenPaths('/a', 3, ['/a/1', '/a/2', '/a/3'])).toEqual(['/a'])
  expect(chosenPaths('/a', 3, ['/a/1'])).toEqual(['/a/1'])
  expect(chosenPaths('/a', 1, ['/a/1'])).toEqual(['/a/1'])
})

test('the parts of the settings', () => {
  const parts: SettingsPart[] = [
    { part: 'templates', paths: ['/boot/config/plugins/dockerMan/templates-user'] },
    { part: 'plugins', paths: ['/boot/config/plugins'] },
    { part: 'users', paths: ['/boot/config/passwd', '/boot/config/shadow'] },
  ]
  expect(partPaths(parts[2]!.paths)).toBe('config/passwd, shadow')
  expect(settingsPaths(parts, ['templates'])).toEqual(['/boot/config/plugins/dockerMan/templates-user'])
  expect(settingsPaths(parts, ['templates', 'plugins'])).toEqual(['/boot/config/plugins'])
})

test('files are restored beside where they came from, never into a new share', () => {
  const shares = ['/mnt/user/doc', '/mnt/user/documents']
  expect(usualFolder('/mnt/user/documents/Taxes', shares)).toBe('/mnt/user/documents/restored')
  expect(usualFolder('/mnt/user/documents', shares)).toBe('/mnt/user/documents/restored')
  expect(usualFolder('/mnt/user/gone/Taxes', shares)).toBe('')
})

test('the folders of a stack that are set aside', () => {
  const app = (project: string) =>
    ({
      parts: [
        { kind: 'project', label: 'media', path: project },
        { kind: 'folder', label: 'appdata/media', path: '/mnt/user/appdata/media' },
        { kind: 'reads', label: 'films', path: '/mnt/user/films' },
      ],
    }) as App
  expect(stackAside(app('/boot/config/plugins/compose.manager/projects/media'))).toBe(1)
  expect(stackAside(app('/mnt/user/stacks/media'))).toBe(2)
  expect(stackAside(undefined)).toBe(0)
})

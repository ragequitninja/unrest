import { expect, test } from 'vitest'

import { shellWord } from './shell'

test('only what needs quotes gets them', () => {
  expect(shellWord('s3:https://s3.example.com/b/f')).toBe('s3:https://s3.example.com/b/f')
  expect(shellWord("/mnt/disks/Mum's disk/$x")).toBe("'/mnt/disks/Mum'\\''s disk/$x'")
})

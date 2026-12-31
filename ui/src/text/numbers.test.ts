import { expect, test } from 'vitest'

import { list, plural, size, timeLeft, took } from './numbers'

test.each([
  [0, '0 KB'],
  [120, '1 KB'],
  [402e3, '402 KB'],
  [999_600, '1.0 MB'],
  [2.4e6, '2.4 MB'],
  [9.96e6, '10 MB'],
  [1.2e9, '1.2 GB'],
  [9.96e9, '10 GB'],
  [999.6e9, '1.00 TB'],
  [3.66e12, '3.66 TB'],
  [10.34e12, '10.3 TB'],
])('size of %d', (bytes, text) => expect(size(bytes)).toBe(text))

test.each([
  [0.2, '1 s'],
  [8, '8 s'],
  [59.6, '1 min'],
  [840, '14 min'],
  [3600, '1 h'],
  [4320, '1 h 12 min'],
])('took %d s', (s, text) => expect(took(s)).toBe(text))

test.each([
  [20, 'About a minute left'],
  [370, 'About 6 minutes left'],
  [3900, 'About an hour left'],
  [7200, 'About 2 hours left'],
  [6 * 86400, 'About 6 days left'],
])('%d s left', (s, text) => expect(timeLeft(s)).toBe(text))

test('lists and plurals', () => {
  expect(list([])).toBe('')
  expect(list(['a'])).toBe('a')
  expect(list(['a', 'b', 'c'])).toBe('a, b and c')
  expect(plural(1, 'file')).toBe('1 file')
  expect(plural(4211, 'file')).toBe('4,211 files')
})

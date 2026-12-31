import { expect, test } from 'vitest'

import { marked } from './marked'

const bold = (text: string, names: string[]) => marked(text, names).filter((p) => p.bold).map((p) => p.text)

test('names in a sentence', () => {
  expect(bold('The copy USB disk to B2 waits.', ['USB disk', 'USB disk to B2'])).toEqual(['USB disk to B2'])
  expect(bold('Appsolute is not Apps.', ['Apps'])).toEqual(['Apps'])
  expect(bold('A (b*) and more', ['(b*)', ''])).toEqual(['(b*)'])
  expect(marked('Nothing here', [])).toEqual([{ text: 'Nothing here', bold: false }])
})

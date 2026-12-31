import { expect, test } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'

import { changed, useDraft } from './dirty'

test('only what differs is sent', () => {
  const base = { name: 'a', apps: [{ id: 'x' }], size: 1 }
  expect(changed({ name: 'b', apps: [{ id: 'x' }], size: 1 }, base)).toEqual({ name: 'b' })
})

test('a form follows what is stored until it is edited', async () => {
  const stored = ref<{ name: string } | undefined>()
  const { form, dirty, reset } = effectScope().run(() => useDraft(() => stored.value))!
  expect(form.value).toBeUndefined()
  stored.value = { name: 'a' }
  await nextTick()
  expect(form.value).toEqual({ name: 'a' })
  form.value!.name = 'mine'
  stored.value = { name: 'theirs' }
  await nextTick()
  expect(form.value).toEqual({ name: 'mine' })
  expect(dirty.value).toBe(true)
  reset()
  expect(form.value).toEqual({ name: 'theirs' })
  expect(dirty.value).toBe(false)
})

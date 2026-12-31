import { beforeEach, expect, test, vi } from 'vitest'

import { api } from './api/client'
import { loadAll, lost, noFolder } from './store'

let unreadable = false
const answer = (path: string) => {
  if (path === '/v1/status')
    return {
      time_zone: 'UTC',
      array: { state: 'started' },
      data_folder: { path: '', state: 'missing' },
      attention: unreadable ? [{ kind: 'settings_unreadable' }] : [],
    }
  return { destinations: [], backups: [], copies: [], apps: [], runs: [], docker: { state: 'on' } }
}

beforeEach(() => {
  vi.spyOn(api, 'GET').mockImplementation((async (path: string) => ({
    data: answer(path),
    response: new Response(),
  })) as never)
})

test('unreadable settings are not a missing data folder', async () => {
  unreadable = true
  await loadAll()
  expect([lost.value, noFolder.value]).toEqual([true, false])
  unreadable = false
  await loadAll()
  expect([lost.value, noFolder.value]).toEqual([false, true])
})

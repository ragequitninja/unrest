import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { effectScope } from 'vue'

import { api } from './api/client'
import type { Operation } from './api/types'
import { useOperation } from './operations'

const gone = { error: { detail: 'There is no such operation.' }, response: new Response(null, { status: 404 }) }
const found = (op: Partial<Operation>) => ({ data: op, response: new Response() })
const op = (id: string, state: string) => ({ id, state, progress_permille: 0 }) as Operation

beforeEach(() => void vi.useFakeTimers())
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function follow(answers: unknown[], start: () => Promise<Operation>, once?: boolean) {
  const get = vi.spyOn(api, 'GET')
  for (const a of answers) get.mockResolvedValueOnce(a as never)
  const { run, running } = effectScope().run(() => useOperation(once))!
  const result = run(start)
  result.catch(() => {})
  return { result, running }
}

test('one the daemon forgot is started again, once', async () => {
  const start = vi.fn().mockResolvedValueOnce(op('a', 'RUNNING')).mockResolvedValueOnce(op('b', 'RUNNING'))
  const { result, running } = follow([gone, found({ ...op('b', 'SUCCEEDED'), result: { hits: [] } })], start)
  await vi.runAllTimersAsync()
  expect(await result).toEqual({ hits: [] })
  expect(start).toHaveBeenCalledTimes(2)
  expect(running.value).toBe(false)
})

test('lost for good is no error', async () => {
  const start = vi.fn().mockResolvedValue(op('a', 'RUNNING'))
  const { result } = follow([gone], start, true)
  await vi.runAllTimersAsync()
  expect(await result).toBeUndefined()
  expect(start).toHaveBeenCalledTimes(1)
})

test('one cancelled while it starts gives nothing and is cancelled there', async () => {
  const post = vi.spyOn(api, 'POST').mockResolvedValue(found({}) as never)
  const { run, cancel, running } = effectScope().run(() => useOperation())!
  let started = (_: Operation) => {}
  const result = run(() => new Promise((done) => (started = done)))
  cancel()
  expect(running.value).toBe(false)
  started(op('a', 'RUNNING'))
  expect(await result).toBeUndefined()
  expect(post).toHaveBeenCalledWith('/v1/operations/{id}/cancel', { params: { path: { id: 'a' } } })
})

test('leaving cancels a look, never a removal', async () => {
  const post = vi.spyOn(api, 'POST').mockResolvedValue(found({}) as never)
  for (const once of [false, true]) {
    const scope = effectScope()
    const { run } = scope.run(() => useOperation(once))!
    void run(async () => op('a', 'RUNNING'))
    await vi.advanceTimersByTimeAsync(10)
    scope.stop()
    await vi.runAllTimersAsync()
  }
  expect(post).toHaveBeenCalledTimes(1)
})

test('a failure is told in its own words', async () => {
  const failed = { ...op('a', 'FAILED'), problem: { type: 'x', title: 'No', status: 500, detail: 'The disk is full.' } }
  const { result } = follow([], async () => failed as Operation)
  await expect(result).rejects.toThrow('The disk is full.')
})

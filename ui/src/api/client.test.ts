import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api, ApiError, connectTo, link, must, queryString } from './client'

const answers = vi.fn<(url: string, init: RequestInit) => Response>()
const json = (body: unknown, status = 200, type = 'application/json') =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': type } })
const problem = (status: number, slug: string, detail: string) =>
  json({ type: `problem:${slug}`, title: 'No', status, detail }, status, 'application/problem+json')

beforeEach(() => {
  connectTo('/plugins/x/include/api.php', 'TOKEN')
  link.value = 'up'
  vi.stubGlobal('fetch', async (url: string, init: RequestInit) => answers(url, init))
})
afterEach(() => {
  vi.unstubAllGlobals()
  answers.mockReset()
})

const pause = () => api.POST('/v1/settings/pause')
const status = () => api.GET('/v1/status')

test('a GET carries its path and its query as one string', async () => {
  answers.mockReturnValue(json({ runs: [] }))
  must(await api.GET('/v1/activity', { params: { query: { kind: 'copies', limit: 25 } } }))
  const url = new URL(answers.mock.calls[0]![0], 'http://tower')
  expect(url.searchParams.get('path')).toBe('/v1/activity')
  expect(url.searchParams.get('query')).toBe('kind=copies&limit=25')
})

test('a write is a form with the token', async () => {
  answers.mockReturnValue(new Response(null, { status: 204 }))
  must(await api.PATCH('/v1/backups/{id}', { params: { path: { id: 'a b' } }, body: { name: 'Docs & more' } }))
  const [, init] = answers.mock.calls[0]!
  const form = init.body as URLSearchParams
  expect(init.method).toBe('POST')
  expect(form.get('method')).toBe('PATCH')
  expect(form.get('path')).toBe('/v1/backups/a%20b')
  expect(form.get('csrf_token')).toBe('TOKEN')
  expect(JSON.parse(form.get('body')!)).toEqual({ name: 'Docs & more' })
})

test('a refusal is told in the daemon’s words', async () => {
  answers.mockReturnValue(problem(422, 'invalid', 'Choose a backup.'))
  const answer = await pause()
  expect(() => must(answer)).toThrow('Choose a backup.')
  expect(link.value).toBe('up')
})

test('only the shim’s own 503 means the service is down', async () => {
  answers.mockReturnValue(problem(503, 'unreachable', 'No answer from nas.'))
  await status()
  expect(link.value).toBe('up')
  answers.mockReturnValue(problem(503, 'not-running', "The backup service isn't running."))
  await status()
  expect(link.value).toBe('down')
  answers.mockReturnValue(json({}))
  await status()
  expect(link.value).toBe('up')
})

test('a read turned away for a moment is asked again, a write never', async () => {
  vi.useFakeTimers()
  answers.mockImplementation(() => problem(503, 'unavailable', 'Try again in a moment.'))
  await pause()
  expect(answers).toHaveBeenCalledTimes(1)
  answers.mockReset()
  answers.mockReturnValueOnce(problem(503, 'unavailable', 'Try again in a moment.')).mockReturnValueOnce(json({}))
  const answer = status()
  await vi.runAllTimersAsync()
  expect((await answer).response.ok).toBe(true)
  expect(answers).toHaveBeenCalledTimes(2)
  vi.useRealTimers()
})

test.each([
  ['an empty 200, as 7.2 has it', () => new Response(null, { status: 200 })],
  ['a 403 of the webGui', () => json({ error: 'wrong csrf_token' }, 403)],
  ['the sign-in page', () => new Response('<html>', { status: 200, headers: { 'Content-Type': 'text/html; charset=UTF-8' } })],
])('a refused token: %s', async (_, answer) => {
  answers.mockImplementation(answer)
  await expect(pause()).rejects.toThrow('This page is out of date')
  expect(link.value).toBe('expired')
  answers.mockImplementation(() => json({}))
  await status()
  expect(link.value).toBe('expired')
})

test('the daemon’s own 403 is not a refused token', async () => {
  answers.mockReturnValue(problem(403, 'forbidden', 'Not from here.'))
  await pause()
  expect(link.value).toBe('up')
})

test('a server that is gone', async () => {
  answers.mockImplementation(() => {
    throw new TypeError('NetworkError')
  })
  await expect(status()).rejects.toThrow("This server can't be reached.")
  expect(link.value).toBe('offline')
})

test('a slow answer', async () => {
  answers.mockImplementation(() => {
    throw new DOMException('late', 'TimeoutError')
  })
  await expect(status()).rejects.toThrow('took too long')
  expect(link.value).toBe('up')
})

test('queries have only what the shim takes', () => {
  expect(queryString({ path: ['/mnt/user/a b', '/mnt/user/c+d#e'], assignments: false })).toBe(
    'path=%2Fmnt%2Fuser%2Fa%20b&path=%2Fmnt%2Fuser%2Fc%2Bd%23e&assignments=false',
  )
})

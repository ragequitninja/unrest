import createClient from 'openapi-fetch'
import { ref } from 'vue'

import type { paths } from './schema'
import type { Problem } from './types'

// The page's requests go through the shim, which carries a GET as it is and
// everything else as a form POST the webGui checks the token of.

const TIMEOUT = 60_000
const RETRY = 1500

export type Link = 'up' | 'down' | 'offline' | 'expired'

// link is down while the daemon isn't running, offline while the server itself
// can't be reached, and expired once the webGui no longer takes this page's
// session or token.
export const link = ref<Link>('up')

let shim = ''
let token = ''

export function connectTo(url: string, csrf: string) {
  shim = url
  token = csrf
}

export class ApiError extends Error {
  readonly status: number
  readonly problem?: Problem
  constructor(message: string, status = 0, problem?: Problem) {
    super(message)
    this.status = status
    this.problem = problem
  }
}

const EXPIRED = 'This page is out of date. Load it again and repeat what you did.'

function expired(): never {
  link.value = 'expired'
  throw new ApiError(EXPIRED, 403)
}

// A 7.2 webGui answers a refused token with an empty 200, later ones with a
// 403 of their own, and an ended session leads to the sign-in page.
async function refused(answer: Response, write: boolean): Promise<boolean> {
  const type = answer.headers.get('Content-Type') ?? ''
  if (answer.redirected || type.startsWith('text/html')) return true
  if (answer.status === 200) return write && !type
  return answer.status === 403 && (await answer.clone().text()).includes('csrf_token')
}

async function problemOf(answer: Response): Promise<string | undefined> {
  if (answer.status !== 503) return undefined
  const p = (await answer.clone().json().catch(() => null)) as Problem | null
  return p?.type
}

const pause = (ms: number) => new Promise((done) => setTimeout(done, ms))

async function carry(request: Request, tries = 4): Promise<Response> {
  const url = new URL(request.url)
  const query = url.search.slice(1)
  const write = request.method !== 'GET'
  const form = new URLSearchParams({ path: url.pathname, query })
  if (write) {
    form.set('csrf_token', token)
    form.set('method', request.method)
    form.set('body', await request.text())
  }

  let answer: Response
  try {
    answer = await fetch(write ? shim : `${shim}?${form}`, {
      method: write ? 'POST' : 'GET',
      body: write ? form : undefined,
      signal: AbortSignal.timeout(TIMEOUT),
    })
  } catch (err) {
    const slow = err instanceof DOMException && err.name === 'TimeoutError'
    if (!slow && link.value !== 'expired') link.value = 'offline'
    throw new ApiError(slow ? 'The backup service took too long to answer.' : "This server can't be reached.")
  }

  if (await refused(answer, write)) expired()
  const problem = await problemOf(answer)
  // Reads can go on after the token has changed, and that page still has to go.
  if (link.value !== 'expired') link.value = problem === 'problem:not-running' ? 'down' : 'up'
  // The daemon turns requests away for a moment while it starts or stops.
  if (problem === 'problem:unavailable' && !write && tries > 1) {
    await pause(RETRY)
    return carry(request, tries - 1)
  }
  return answer
}

export const api = createClient<paths>({ baseUrl: 'http://daemon', fetch: (request: Request) => carry(request) })

// must gives an answer's data, or throws the daemon's own words for the owner.
export function must<T>(answer: { data?: T; error?: unknown; response: Response }): T {
  if (answer.response.ok) return answer.data as T
  const p = (typeof answer.error === 'object' ? answer.error : null) as Problem | null
  throw new ApiError(p?.detail || p?.title || 'The backup service gave no reason.', answer.response.status, p ?? undefined)
}

export const message = (err: unknown) => (err instanceof Error ? err.message : String(err))

type Query = Record<string, string | boolean | string[]>

export function queryString(query: Query): string {
  const out = new URLSearchParams()
  for (const [key, v] of Object.entries(query)) {
    for (const one of Array.isArray(v) ? v : [v]) out.append(key, String(one))
  }
  // The shim takes no "+" for a space.
  return out.toString().replaceAll('+', '%20')
}

// left tells whether a frame shows something other than the blank page it began
// with. Firefox shows JSON in a viewer the page can't look into, and says
// nothing about loading it.
function left(frame: HTMLIFrameElement): boolean {
  try {
    return frame.contentWindow?.location.href !== 'about:blank'
  } catch {
    return true
  }
}

async function whyNot(form: URLSearchParams): Promise<string> {
  try {
    const answer = await fetch(shim, { method: 'POST', body: form, signal: AbortSignal.timeout(TIMEOUT) })
    if (await refused(answer, true)) return EXPIRED
    if (!answer.ok) return ((await answer.json()) as Problem).detail || 'The backup service gave no reason.'
    await answer.body?.cancel()
  } catch {
    return "This server can't be reached."
  }
  return 'Try it again.'
}

// download has the browser save the answer to a GET that needs the token, which
// only a real form can do without holding the file in memory. A saved file never
// opens in the frame, so a frame that shows something means there is no file.
export function download(
  path: '/v1/restore/download' | '/v1/restore/settings/download',
  query: Query,
  failed: (why: string) => void,
) {
  document.querySelector('iframe[name=download]')?.remove()
  const frame = document.createElement('iframe')
  frame.name = 'download'
  frame.hidden = true
  document.body.append(frame)

  const fields = new URLSearchParams({ csrf_token: token, method: 'GET', path, query: queryString(query) })
  const form = document.createElement('form')
  form.method = 'POST'
  form.action = shim
  form.target = frame.name
  for (const [name, value] of fields) {
    const input = document.createElement('input')
    input.type = 'hidden'
    input.name = name
    input.value = value
    form.append(input)
  }
  document.body.append(form)
  form.submit()
  form.remove()

  const watch = setInterval(async () => {
    if (frame.isConnected && !left(frame)) return
    clearInterval(watch)
    if (!frame.isConnected) return
    frame.remove()
    failed(await whyNot(fields))
  }, 500)
}

export const iconUrl = (app: string) =>
  `${shim}?${new URLSearchParams({ path: `/v1/apps/${encodeURIComponent(app)}/icon` })}`

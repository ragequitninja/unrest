import { onScopeDispose, ref } from 'vue'

import { api, ApiError, must } from './api/client'
import type { Operation } from './api/types'
import { onEvent } from './events'

const POLL = 1500

// useOperation runs one slow piece of work at a time and follows it to its end.
// Events say when to look; asking every so often covers the ones that are lost.
//
// With once, work that must not be left half done or done twice is neither
// cancelled by leaving the screen nor started again.
export function useOperation(once = false) {
  const running = ref(false)
  const permille = ref(0)
  let id = ''
  let look: (() => void) | undefined

  onEvent((e) => {
    if (!id || e.subject !== id) return
    const p = e.payload as Partial<Operation>
    if (p.progress_permille !== undefined) permille.value = Math.max(permille.value, p.progress_permille)
    if (e.type === 'operation.updated') look?.()
  })

  // turn tells a run that it was cancelled or replaced, also while it starts.
  let turn = 0

  // One that has just finished can't be cancelled, which is fine.
  const stop = (old: string) =>
    void api.POST('/v1/operations/{id}/cancel', { params: { path: { id: old } } }).catch(() => {})

  function cancel() {
    turn++
    running.value = false
    if (id) stop(id)
    id = ''
    look?.()
  }
  onScopeDispose(() => (once ? turn++ : cancel()))

  // run gives the result, or undefined once cancelled or lost, and throws the
  // operation's own reason when it fails. The daemon forgets its operations when
  // the array starts or stops, and one that is lost is started again once.
  async function run<T>(start: () => Promise<Operation>): Promise<T | undefined> {
    cancel()
    const mine = turn
    running.value = true
    permille.value = 0
    let again = !once
    try {
      let op = await start()
      let failures = 0
      while (op.state === 'PENDING' || op.state === 'RUNNING') {
        if (turn !== mine) {
          if (op.id !== id && !once) stop(op.id)
          return undefined
        }
        id = op.id
        await new Promise<void>((done) => {
          look = done
          setTimeout(done, POLL)
        })
        if (turn !== mine) return undefined
        try {
          op = must(await api.GET('/v1/operations/{id}', { params: { path: { id: op.id } } }))
          failures = 0
          permille.value = Math.max(permille.value, op.progress_permille)
        } catch (err) {
          if (err instanceof ApiError && err.status === 404) {
            if (!again) return undefined
            again = false
            op = await start()
          } else if (++failures > 5) throw err
        }
      }
      if (turn !== mine || op.state === 'CANCELLED') return undefined
      if (op.state === 'FAILED') {
        const p = op.problem
        throw new ApiError(p?.detail || p?.title || 'It failed.', p?.status, p)
      }
      permille.value = 1000
      return (op.result ?? {}) as T
    } catch (err) {
      if (turn !== mine) return undefined
      throw err
    } finally {
      if (turn === mine) {
        id = ''
        running.value = false
      }
    }
  }

  return { running, permille, run, cancel }
}

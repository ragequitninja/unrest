import { ref } from 'vue'

import { api, ApiError, message, must } from '@/api/client'
import type { DestinationTestResult, Trust } from '@/api/types'
import { useOperation } from '@/operations'

import { toInput, trust as setTrust, type Draft } from './draft'

// useTest tries what the owner typed. An address not trusted yet stops it with
// trust, and accepting that runs it again.
export function useTest(draft: () => Draft, id?: string) {
  const { running, permille, run, cancel } = useOperation()
  const shown = ref(false)
  const result = ref<DestinationTestResult>()
  const trust = ref<Trust>()
  const error = ref('')
  // refused is that the daemon wouldn't try it at all.
  const refused = ref(false)

  function forget() {
    cancel()
    running.value = shown.value = false
    result.value = trust.value = undefined
    error.value = ''
    refused.value = false
  }

  // start gives whether it passed.
  async function start(): Promise<boolean> {
    forget()
    shown.value = true
    const d = draft()
    try {
      const password = d.kind === 'ssh' && d.signIn === 'password' ? { password: d.password } : {}
      const body = { destination: toInput(d, 'New destination'), ...(id ? { id } : {}), ...password }
      const got = await run<DestinationTestResult>(async () => must(await api.POST('/v1/destinations/test', { body })))
      if (got?.trust) trust.value = got.trust
      else if (got) result.value = got
      return !!got && !got.trust
    } catch (err) {
      error.value = message(err)
      refused.value = err instanceof ApiError && err.status >= 400 && err.status < 500
      return false
    }
  }

  function accept(): Promise<boolean> {
    setTrust(draft(), trust.value?.fingerprint)
    return start()
  }

  return { shown, running, permille, result, trust, error, refused, start, accept, forget }
}

export type Test = ReturnType<typeof useTest>

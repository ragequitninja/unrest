import { effectScope } from 'vue'

import { notify } from '@/actions'
import { api, message, must } from '@/api/client'
import type { DestinationTestResult } from '@/api/types'
import { open } from '@/dialogs'
import TrustAgain from '@/dialogs/TrustAgain.vue'
import { useOperation } from '@/operations'
import { destinationOf, load } from '@/store'

// testSaved tests a saved destination and tells how it went.
export async function testSaved(id: string) {
  const d = destinationOf(id)
  const scope = effectScope()
  const test = scope.run(useOperation)!
  try {
    const result = await test.run<DestinationTestResult>(async () =>
      must(await api.POST('/v1/destinations/{id}/test', { params: { path: { id } } })),
    )
    if (!result) return
    if (result.trust) return open(TrustAgain, { id, trust: result.trust })
    const wrote = 'rote a small file, read it back and removed it.'
    notify('It works', d?.kind === 'disk' ? `W${wrote}` : `Signed in, w${wrote}`, 'success')
  } catch (err) {
    notify('The test failed', message(err), 'warning')
  } finally {
    scope.stop()
    void load('destinations', 'status')
  }
}

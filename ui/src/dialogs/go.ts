import { close } from '@/dialogs'
import { router } from '@/router'

// toOverview is where a run just started can be watched.
export function toOverview() {
  close()
  void router.push({ name: 'overview' })
}

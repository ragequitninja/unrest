import { ref } from 'vue'

import { message } from './api/client'
import { open } from './dialogs'
import Notice from './dialogs/Notice.vue'

export type Icon = 'warning' | 'success' | 'info' | 'error'

export const notify = (title: string, text: string, icon: Icon = 'info') => open(Notice, { title, text, icon })

// useAction runs one request at a time: busy turns its buttons off, and error
// is what went wrong with the last.
export function useAction() {
  const busy = ref(false)
  const error = ref('')
  async function run(fn: () => unknown): Promise<boolean> {
    if (busy.value) return false
    busy.value = true
    error.value = ''
    try {
      await fn()
      return true
    } catch (err) {
      error.value = message(err)
      return false
    } finally {
      busy.value = false
    }
  }
  return { busy, error, run }
}

// act is useAction for a button with no room beside it: what went wrong is told
// in a box.
export function useAct() {
  const { busy, error, run } = useAction()
  const act = async (fn: () => unknown) => {
    if (!busy.value && !(await run(fn))) notify("That didn't work", error.value, 'error')
  }
  return { busy, act }
}

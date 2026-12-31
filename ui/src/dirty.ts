import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'

import { open } from './dialogs'
import LeaveForm from './dialogs/LeaveForm.vue'

// clone goes through JSON, as what a form holds came from it.
export const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)

// changed is what of form differs from base, for a PATCH.
export function changed<T extends object>(form: T, base: T): Partial<T> {
  const out: Partial<T> = {}
  for (const key of Object.keys(form) as (keyof T)[]) if (!same(form[key], base[key])) out[key] = form[key]
  return out
}

// useDraft is the form over what is stored. It follows what is stored until the
// owner changes something, and then only Reset or saving gives it up.
export function useDraft<T extends object>(stored: () => T | undefined) {
  const form = ref<T>() as Ref<T | undefined>
  const base = ref<T>() as Ref<T | undefined>
  const dirty = computed(() => !!form.value && !same(form.value, base.value))

  function reset(to = stored()) {
    form.value = to && clone(to)
    base.value = to && clone(to)
  }
  watch(stored, (now) => dirty.value || same(now, base.value) || reset(now), { immediate: true })

  return { form, base, dirty, reset }
}

// useLeaveGuard asks before unsaved changes are left behind.
export function useLeaveGuard(unsaved: () => boolean, text = "What you changed here isn't saved yet.") {
  let agreed = false
  const guard = () => {
    if (agreed || !unsaved()) return true
    return new Promise<boolean>((answer) => open(LeaveForm, { answer, text }))
  }
  onBeforeRouteLeave(guard)
  onBeforeRouteUpdate(guard)

  const unload = (e: BeforeUnloadEvent) => {
    if (!agreed && unsaved()) e.preventDefault()
  }
  addEventListener('beforeunload', unload)
  onScopeDispose(() => removeEventListener('beforeunload', unload))

  // free lets the page go without asking, once it has saved or was cancelled.
  return { free: () => (agreed = true) }
}

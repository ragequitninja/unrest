import { shallowRef, type Component } from 'vue'

export interface Shown {
  is: Component
  props: Record<string, unknown>
  key: number
}

export const shown = shallowRef<Shown | null>(null)
let count = 0

// open shows a dialog over the page, in place of the one there.
export function open(is: Component, props: Record<string, unknown> = {}) {
  shown.value = { is, props, key: ++count }
}

export const close = () => (shown.value = null)

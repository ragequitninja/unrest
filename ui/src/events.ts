import { onScopeDispose, ref } from 'vue'

import { CHANNEL } from './product'

export interface Event {
  type: string
  subject?: string
  payload: unknown
}

// live is whether the daemon's events are arriving.
export const live = ref(false)

type Listener = (e: Event) => void
const listeners = new Set<Listener>()
const reconnected = new Set<() => void>()

// nchan first replays what it still holds, which can be older than what the
// page then fetches, so events count only once that is over.
const REPLAY = 700

export function subscribe() {
  const Subscriber = window.NchanSubscriber
  if (!Subscriber) return
  let settle: ReturnType<typeof setTimeout> | undefined
  const sub = new Subscriber(`/sub/${CHANNEL}`, { subscriber: 'websocket', reconnectTimeout: 5000 })
  sub.on('message', (text) => {
    if (!live.value) return
    let e: Event
    try {
      e = JSON.parse(text)
    } catch {
      return
    }
    for (const fn of [...listeners]) fn(e)
  })
  sub.on('connect', () => {
    clearTimeout(settle)
    settle = setTimeout(() => {
      live.value = true
      for (const fn of [...reconnected]) fn()
    }, REPLAY)
  })
  const lost = () => {
    clearTimeout(settle)
    live.value = false
  }
  sub.on('disconnect', lost)
  sub.on('error', lost)
  sub.start()
}

// onEvent follows the events for as long as the calling component is there.
export function onEvent(fn: Listener) {
  listeners.add(fn)
  onScopeDispose(() => listeners.delete(fn))
}

// onReconnect runs once events arrive again, since some may have been missed.
export function onReconnect(fn: () => void) {
  reconnected.add(fn)
  onScopeDispose(() => reconnected.delete(fn))
}

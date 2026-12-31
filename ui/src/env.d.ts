/// <reference types="vite/client" />

interface NchanSubscriber {
  on(event: 'message', fn: (text: string) => void): this
  on(event: 'connect' | 'disconnect' | 'error', fn: () => void): this
  start(): void
  stop(): void
}

// What the webGui's own scripts put on every page.
interface Window {
  jQuery?: (ready: () => void) => void
  NchanSubscriber?: new (url: string, options: { subscriber: string; reconnectTimeout: number }) => NchanSubscriber
}

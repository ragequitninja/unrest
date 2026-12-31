import { onMounted, onUnmounted, type Ref } from 'vue'

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]):not([type=hidden]), select:not([disabled]), textarea:not([disabled]), [tabindex="0"]'

const focusable = (box: HTMLElement) =>
  [...box.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((e) => e.getClientRects().length > 0)

// useFocusTrap keeps the keyboard inside a dialog, closes it with Escape, and
// gives the focus back to what opened it.
export function useFocusTrap(box: Ref<HTMLElement | null>, close: () => void) {
  const opener = document.activeElement

  function key(e: KeyboardEvent) {
    if (!box.value) return
    if (e.key === 'Escape') {
      e.preventDefault()
      close()
      return
    }
    if (e.key !== 'Tab') return
    const all = focusable(box.value)
    const [first, last] = [all[0], all[all.length - 1]]
    const at = document.activeElement
    const outside = !box.value.contains(at) || at === box.value
    if (e.shiftKey ? at === first || outside : at === last || outside) {
      e.preventDefault()
      ;(e.shiftKey ? last : first)?.focus()
    }
  }

  onMounted(() => {
    document.addEventListener('keydown', key)
    box.value?.focus()
  })
  onUnmounted(() => {
    document.removeEventListener('keydown', key)
    if (opener instanceof HTMLElement && opener.isConnected) opener.focus()
  })
}

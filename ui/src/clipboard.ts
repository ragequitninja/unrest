// copyText works over plain HTTP too, where browsers have no clipboard API and
// most servers are.
export async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Refused, for example without focus: the old way may still work.
    }
  }
  const at = document.activeElement
  const area = document.createElement('textarea')
  area.value = text
  area.style.cssText = 'position:fixed;opacity:0'
  // A dialog keeps the focus, so the field goes inside the one that has it.
  ;(at?.closest('[role=dialog]') ?? document.body).append(area)
  area.select()
  const done = document.execCommand('copy')
  area.remove()
  if (at instanceof HTMLElement) at.focus()
  return done
}
